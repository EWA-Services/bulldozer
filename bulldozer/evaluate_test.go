// Copyright 2018 Palantir Technologies, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package bulldozer

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/go-github/v93/github"
	"github.com/palantir/bulldozer/pull"
	"github.com/palantir/bulldozer/pull/pulltest"
	"github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDependabotIsNotMergedByBulldozer(t *testing.T) {
	for _, labels := range [][]string{{"automerge"}, {"automerge", "dependencies"}, nil} {
		pullContext := &pulltest.MockPullContext{
			AuthorValue:           "dependabot[bot]",
			LabelValue:            labels,
			RequiredStatusesValue: []string{"CI"},
			SuccessStatusesValue:  []string{"CI"},
			AutoMergeValue:        true,
		}
		allowed, err := ShouldMergePR(context.Background(), pullContext, MergeConfig{
			Trigger: Signals{Labels: []string{"automerge"}, AutoMerge: true},
		})
		require.NoError(t, err)
		assert.False(t, allowed)
	}

	pullContext := pull.NewGithubContext(nil, &github.PullRequest{
		User: &github.User{Login: github.Ptr("dependabot[bot]")},
	})
	allowed, err := ShouldMergePR(context.Background(), pullContext, MergeConfig{AllowMergeWithNoChecks: true})
	require.NoError(t, err)
	assert.False(t, allowed)
}

func TestHumanAutomergeRemainsAvailable(t *testing.T) {
	pullContext := &pulltest.MockPullContext{
		AuthorValue:           "jai",
		LabelValue:            []string{"automerge"},
		RequiredStatusesValue: []string{"CI"},
		SuccessStatusesValue:  []string{"CI"},
	}
	allowed, err := ShouldMergePR(context.Background(), pullContext, MergeConfig{
		Trigger: Signals{Labels: []string{"automerge"}},
	})
	require.NoError(t, err)
	assert.True(t, allowed)
}

func TestDependencyTitlesRequireManualMerge(t *testing.T) {
	for _, title := range []string{
		"ci(deps): pin and update action SHAs",
		"chore(deps-dev): Bump a development dependency",
		"build(deps)!: Bump a major dependency",
		"Bump actions/checkout from 5 to 6",
		"Bump the all-actions group across 1 directory with 2 updates",
		"Bump the dev-dependencies group across 2 directories with 6 updates",
		"Bump the all-actions group with 4 updates",
		"Bump golang.org/x/net from 0.23.0 to 0.24.0 in /tools",
		"Bump github.com/foo/bar from v1.2.3 to v1.3.0-rc.1",
	} {
		pullContext := &pulltest.MockPullContext{
			AuthorValue:           "finn-devops",
			TitleValue:            title,
			LabelValue:            []string{"automerge"},
			RequiredStatusesValue: []string{"CI"},
			SuccessStatusesValue:  []string{"CI"},
		}
		allowed, err := ShouldMergePR(context.Background(), pullContext, MergeConfig{
			Trigger: Signals{Labels: []string{"automerge"}},
		})
		require.NoError(t, err)
		assert.False(t, allowed, title)
	}
}

func TestOrdinaryTitlesKeepAutomerge(t *testing.T) {
	for _, title := range []string{
		"fix(deps-policy): preserve reviewer routing",
		"ci(deps-review): update policy checks",
		"Bump timeout from 30s to 2m",
		"Bump reviewer count from 1 to 2",
	} {
		pullContext := &pulltest.MockPullContext{
			AuthorValue:           "jai",
			TitleValue:            title,
			LabelValue:            []string{"automerge"},
			RequiredStatusesValue: []string{"CI"},
			SuccessStatusesValue:  []string{"CI"},
		}
		allowed, err := ShouldMergePR(context.Background(), pullContext, MergeConfig{
			Trigger: Signals{Labels: []string{"automerge"}},
		})
		require.NoError(t, err)
		assert.True(t, allowed, title)
	}
}

func TestSimpleXListed(t *testing.T) {
	mergeConfig := MergeConfig{
		Trigger: Signals{
			Labels:            []string{"LABEL_MERGE"},
			Comments:          []string{"FULL_COMMENT_PLZ_MERGE"},
			CommentSubstrings: []string{":+1:"},
			PRBodySubstrings:  []string{"BODY_MERGE_PLZ"},
			Branches:          []string{"develop"},
		},
		Ignore: Signals{
			Labels:            []string{"LABEL_NOMERGE"},
			Comments:          []string{"NO_WAY"},
			CommentSubstrings: []string{":-1:"},
			PRBodySubstrings:  []string{"BODY_NOMERGE"},
			Branches:          []string{"master"},
		},
	}

	ctx := context.Background()

	t.Run("errCommentFailsClosedDenylist", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			CommentErrValue: errors.New("failure"),
		}

		actual, _, err := IsPRIgnored(ctx, pc, mergeConfig.Ignore)
		require.NotNil(t, err)
		assert.True(t, actual)
	})

	t.Run("errCommentFailsClosedAllowlist", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			CommentErrValue: errors.New("failure"),
		}

		actual, _, err := IsPRTriggered(ctx, pc, mergeConfig.Trigger)
		require.NotNil(t, err)
		assert.False(t, actual)
	})

	t.Run("errLabelFailsClosedAllowlist", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			LabelErrValue: errors.New("failure"),
		}

		actual, _, err := IsPRTriggered(ctx, pc, mergeConfig.Trigger)
		require.NotNil(t, err)
		assert.False(t, actual)
	})

	t.Run("errCommentsFailsClosedAllowlist", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			CommentErrValue: errors.New("failure"),
		}

		actual, _, err := IsPRTriggered(ctx, pc, mergeConfig.Trigger)
		require.NotNil(t, err)
		assert.False(t, actual)
	})
}

func TestShouldMerge(t *testing.T) {
	mergeConfig := MergeConfig{
		Trigger: Signals{
			Labels:            []string{"LABEL_MERGE", "LABEL2_MERGE"},
			Comments:          []string{"FULL_COMMENT_PLZ_MERGE"},
			CommentSubstrings: []string{":+1:", ":y:"},
		},
		Ignore: Signals{
			Labels:            []string{"LABEL_NOMERGE"},
			Comments:          []string{"NO_WAY"},
			CommentSubstrings: []string{":-1:"},
		},
		AllowMergeWithNoChecks: true,
	}

	ctx := context.Background()

	t.Run("fullCommentShouldMerge", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			CommentValue: []string{"FULL_COMMENT_PLZ_MERGE"},
		}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, mergeConfig)

		require.Nil(t, err)
		assert.True(t, actualShouldMerge)
	})

	t.Run("partialCommentShouldntMerge", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			CommentValue: []string{"This is not a FULL_COMMENT_PLZ_MERGE"},
		}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, mergeConfig)

		require.Nil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("labelShouldMerge", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			LabelValue: []string{"LABEL_MERGE"},
		}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, mergeConfig)

		require.Nil(t, err)
		assert.True(t, actualShouldMerge)
	})

	t.Run("labelShouldMergeCaseInsensitive", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			LabelValue: []string{"LABEL_merGE"},
		}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, mergeConfig)

		require.Nil(t, err)
		assert.True(t, actualShouldMerge)
	})

	t.Run("noContextShouldntMerge", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			LabelValue:   []string{"NOT_A_LABEL"},
			CommentValue: []string{"commenta", "foo", "bar", "baz\n\rbaz"},
		}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, mergeConfig)

		require.Nil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("noMatchingShouldntMerge", func(t *testing.T) {
		pc := &pulltest.MockPullContext{}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, mergeConfig)

		require.Nil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("ignoreOverridesAllowlist", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			LabelValue:   []string{"LABEL2_MERGE"},
			CommentValue: []string{"NO_WAY"},
		}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, mergeConfig)

		require.Nil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("labelCausesDenylist", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			LabelValue: []string{"LABEL_NOMERGE"},
		}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, mergeConfig)

		require.Nil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("labelCausesDenylistCaseInsensitive", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			LabelValue: []string{"LABEL_nomERGE"},
		}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, mergeConfig)

		require.Nil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("substringCausesAllowlist", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			LabelValue:   []string{"NOT_A_LABEL"},
			CommentValue: []string{"a comment", "another comment", "this is good :+1: yep"},
		}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, mergeConfig)

		require.Nil(t, err)
		assert.True(t, actualShouldMerge)
	})

	t.Run("substringCausesDenylist", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			LabelValue:   []string{"LABEL_NOMERGE"},
			CommentValue: []string{"a comment", "another comment", "this is no good nope\n\r:-1:"},
		}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, mergeConfig)

		require.Nil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("failClosedOnLabelErr", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			LabelValue:    []string{"LABEL_NOMERGE"},
			CommentValue:  []string{"a comment", "another comment", "this is no good nope\n\r:-1:"},
			LabelErrValue: errors.New("failure"),
		}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, mergeConfig)

		require.NotNil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("failClosedOnCommentErr", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			CommentValue:    []string{"a comment", "another comment", "this is no good nope\n\r:-1:"},
			CommentErrValue: errors.New("failure"),
		}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, mergeConfig)

		require.NotNil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("failClosedOnRequiredStatusCheckErr", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			LabelValue:               []string{"LABEL_MERGE"},
			RequiredStatusesErrValue: errors.New("failure"),
		}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, mergeConfig)

		require.NotNil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("failClosedOnSuccessStatusCheckErr", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			LabelValue:              []string{"LABEL_MERGE"},
			SuccessStatusesErrValue: errors.New("failure"),
		}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, mergeConfig)

		require.NotNil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("allStatusChecksMet", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			LabelValue:            []string{"LABEL_MERGE"},
			SuccessStatusesValue:  []string{"StatusCheckA", "StatusCheckB"},
			RequiredStatusesValue: []string{"StatusCheckB", "StatusCheckA"},
		}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, mergeConfig)

		require.Nil(t, err)
		assert.True(t, actualShouldMerge)
	})

	t.Run("notAllStatusChecksMet", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			LabelValue:            []string{"LABEL_MERGE"},
			SuccessStatusesValue:  []string{"StatusCheckA"},
			RequiredStatusesValue: []string{"StatusCheckA", "StatusCheckB"},
		}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, mergeConfig)

		require.Nil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("travisCiPushCheckMet", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			LabelValue:            []string{"LABEL_MERGE"},
			SuccessStatusesValue:  []string{"continuous-integration/travis-ci/push", "StatusCheckA"},
			RequiredStatusesValue: []string{"continuous-integration/travis-ci"},
		}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, mergeConfig)

		require.Nil(t, err)
		assert.True(t, actualShouldMerge)
	})

	t.Run("travisCiPrCheckMet", func(t *testing.T) {
		pc := &pulltest.MockPullContext{
			LabelValue:            []string{"LABEL_MERGE"},
			SuccessStatusesValue:  []string{"continuous-integration/travis-ci/pr", "StatusCheckA"},
			RequiredStatusesValue: []string{"continuous-integration/travis-ci"},
		}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, mergeConfig)

		require.Nil(t, err)
		assert.True(t, actualShouldMerge)
	})

	diggerConfig := mergeConfig
	diggerConfig.RequiredStatuses = []string{"digger/apply"}
	diggerConfig.RequireDiggerProjectApplies = true

	const zeroChangeTitle = "0 to create 0 to update 0 to delete"
	diggerRun := func(name, conclusion, title string) pull.CheckRun {
		return pull.CheckRun{Name: name, AppSlug: "digger", Conclusion: conclusion, OutputTitle: title}
	}
	diggerPullContext := func(runs ...pull.CheckRun) *pulltest.MockPullContext {
		return &pulltest.MockPullContext{
			LabelValue:           []string{"LABEL_MERGE"},
			SuccessStatusesValue: []string{"digger/plan", "digger/apply"},
			CheckRunsValue:       runs,
		}
	}

	t.Run("diggerOnlyStagingApplyShouldntMerge", func(t *testing.T) {
		pc := diggerPullContext(
			diggerRun("digger/plan", "success", ""),
			diggerRun("digger/apply", "success", ""),
			diggerRun("staging/plan", "success", "1 to create 3 to update 0 to delete"),
			diggerRun("production/plan", "success", "1 to create 3 to update 0 to delete"),
			diggerRun("staging/apply", "success", ""),
		)

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.Nil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("diggerAllProjectAppliesShouldMerge", func(t *testing.T) {
		pc := diggerPullContext(
			diggerRun("digger/plan", "success", ""),
			diggerRun("digger/apply", "success", ""),
			diggerRun("staging/plan", "success", "1 to create 3 to update 0 to delete"),
			diggerRun("production/plan", "success", "1 to create 3 to update 0 to delete"),
			diggerRun("staging/apply", "success", ""),
			diggerRun("production/apply", "success", ""),
		)

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.Nil(t, err)
		assert.True(t, actualShouldMerge)
	})

	t.Run("diggerZeroChangePlanShouldMergeWithoutApply", func(t *testing.T) {
		pc := diggerPullContext(
			diggerRun("digger/plan", "success", ""),
			diggerRun("digger/apply", "success", ""),
			diggerRun("staging/plan", "success", "1 to create 3 to update 0 to delete"),
			diggerRun("production/plan", "success", zeroChangeTitle),
			diggerRun("staging/apply", "success", ""),
		)

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.Nil(t, err)
		assert.True(t, actualShouldMerge)
	})

	t.Run("diggerFailedPlanShouldntMerge", func(t *testing.T) {
		pc := diggerPullContext(
			diggerRun("digger/plan", "success", ""),
			diggerRun("digger/apply", "success", ""),
			diggerRun("staging/plan", "success", "1 to create 3 to update 0 to delete"),
			diggerRun("production/plan", "failure", zeroChangeTitle),
			diggerRun("staging/apply", "success", ""),
		)

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.Nil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("diggerUnfinishedPlanShouldntMerge", func(t *testing.T) {
		pc := diggerPullContext(
			diggerRun("digger/plan", "success", ""),
			diggerRun("digger/apply", "success", ""),
			diggerRun("staging/plan", "success", "1 to create 3 to update 0 to delete"),
			diggerRun("production/plan", "", ""),
			diggerRun("staging/apply", "success", ""),
		)

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.Nil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("diggerOtherAppPlanShouldMergeWithoutApply", func(t *testing.T) {
		pc := diggerPullContext(
			diggerRun("digger/plan", "success", ""),
			diggerRun("digger/apply", "success", ""),
			diggerRun("staging/plan", "success", "1 to create 3 to update 0 to delete"),
			diggerRun("staging/apply", "success", ""),
			pull.CheckRun{Name: "other/plan", AppSlug: "other-app", Conclusion: "success", OutputTitle: "1 to create 0 to update 0 to delete"},
		)

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.Nil(t, err)
		assert.True(t, actualShouldMerge)
	})

	t.Run("diggerNoProjectChecksShouldMerge", func(t *testing.T) {
		pc := diggerPullContext(
			pull.CheckRun{Name: "build", AppSlug: "github-actions", Conclusion: "success"},
		)

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.Nil(t, err)
		assert.True(t, actualShouldMerge)
	})

	t.Run("diggerSettingOffShouldMergeAfterOneApply", func(t *testing.T) {
		settingOff := diggerConfig
		settingOff.RequireDiggerProjectApplies = false
		pc := diggerPullContext(
			diggerRun("digger/plan", "success", ""),
			diggerRun("digger/apply", "success", ""),
			diggerRun("staging/plan", "success", "1 to create 3 to update 0 to delete"),
			diggerRun("production/plan", "success", "1 to create 3 to update 0 to delete"),
			diggerRun("staging/apply", "success", ""),
		)
		pc.CheckRunsErrValue = errors.New("check runs must not be read when the setting is off")

		actualShouldMerge, err := ShouldMergePR(ctx, pc, settingOff)

		require.Nil(t, err)
		assert.True(t, actualShouldMerge)
	})

	t.Run("diggerFailClosedOnCheckRunsErr", func(t *testing.T) {
		pc := diggerPullContext()
		pc.CheckRunsErrValue = errors.New("failure")

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.NotNil(t, err)
		assert.False(t, actualShouldMerge)
	})

	productionApplyRuns := func(productionApply pull.CheckRun) []pull.CheckRun {
		return []pull.CheckRun{
			diggerRun("digger/plan", "success", ""),
			diggerRun("digger/apply", "success", ""),
			diggerRun("staging/plan", "success", "1 to create 3 to update 0 to delete"),
			diggerRun("production/plan", "success", "1 to create 3 to update 0 to delete"),
			diggerRun("staging/apply", "success", ""),
			productionApply,
		}
	}

	t.Run("diggerFailedApplyShouldntMerge", func(t *testing.T) {
		pc := diggerPullContext(productionApplyRuns(diggerRun("production/apply", "failure", ""))...)

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.Nil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("diggerUnfinishedApplyShouldntMerge", func(t *testing.T) {
		pc := diggerPullContext(productionApplyRuns(diggerRun("production/apply", "", ""))...)

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.Nil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("diggerOtherAppApplyShouldntMerge", func(t *testing.T) {
		pc := diggerPullContext(productionApplyRuns(
			pull.CheckRun{Name: "production/apply", AppSlug: "other-app", Conclusion: "success"},
		)...)

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.Nil(t, err)
		assert.False(t, actualShouldMerge)
	})

	diggerYML := `
auto_merge: false
projects:
  - name: staging
    dir: terraform
    workflow: staging
  - name: production
    dir: terraform
    workflow: production
workflows:
  staging:
    plan:
      steps: [init, plan]
`
	affectedPullContext := func(changedFiles []string, runs ...pull.CheckRun) *pulltest.MockPullContext {
		pc := diggerPullContext(runs...)
		pc.ChangedFilesValue = changedFiles
		pc.BaseBranchFilesValue = map[string]string{"digger.yml": diggerYML}
		return pc
	}
	stagingOnlyRuns := func(extra ...pull.CheckRun) []pull.CheckRun {
		return append([]pull.CheckRun{
			diggerRun("digger/plan", "success", ""),
			diggerRun("digger/apply", "success", ""),
			diggerRun("staging/plan", "success", "1 to create 3 to update 0 to delete"),
			diggerRun("staging/apply", "success", ""),
		}, extra...)
	}
	terraformChange := []string{"terraform/main.tf"}

	t.Run("affectedProjectNeverPlannedShouldntMerge", func(t *testing.T) {
		pc := affectedPullContext(terraformChange, stagingOnlyRuns()...)

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.Nil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("affectedProjectFromDiggerYamlNeverPlannedShouldntMerge", func(t *testing.T) {
		pc := affectedPullContext(terraformChange, stagingOnlyRuns()...)
		pc.BaseBranchFilesValue = map[string]string{"digger.yaml": diggerYML}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.Nil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("affectedProjectZeroChangePlanShouldMerge", func(t *testing.T) {
		pc := affectedPullContext(terraformChange, stagingOnlyRuns(
			diggerRun("production/plan", "success", zeroChangeTitle),
		)...)

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.Nil(t, err)
		assert.True(t, actualShouldMerge)
	})

	t.Run("affectedProjectApplyWithoutPlanShouldMerge", func(t *testing.T) {
		pc := affectedPullContext(terraformChange, stagingOnlyRuns(
			diggerRun("production/apply", "success", ""),
		)...)

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.Nil(t, err)
		assert.True(t, actualShouldMerge)
	})

	t.Run("affectedProjectApplyFromOtherAppShouldntMerge", func(t *testing.T) {
		pc := affectedPullContext(terraformChange, stagingOnlyRuns(
			pull.CheckRun{Name: "production/apply", AppSlug: "other-app", Conclusion: "success"},
		)...)

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.Nil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("affectedProjectsWithOnlyDiggerApplyShouldntMerge", func(t *testing.T) {
		pc := affectedPullContext(terraformChange,
			diggerRun("digger/apply", "success", ""),
			diggerRun("staging/apply", "success", ""),
		)

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.Nil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("unaffectedProjectShouldMerge", func(t *testing.T) {
		pc := affectedPullContext([]string{"README.md"}, stagingOnlyRuns()...)

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.Nil(t, err)
		assert.True(t, actualShouldMerge)
	})

	t.Run("noDiggerConfigFileShouldMergePlannedProjects", func(t *testing.T) {
		pc := affectedPullContext(terraformChange, stagingOnlyRuns()...)
		pc.BaseBranchFilesValue = nil

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.Nil(t, err)
		assert.True(t, actualShouldMerge)
	})

	t.Run("invalidDiggerConfigFailsClosed", func(t *testing.T) {
		pc := affectedPullContext(terraformChange, stagingOnlyRuns()...)
		pc.BaseBranchFilesValue = map[string]string{"digger.yml": "projects: ["}

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.NotNil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("changedFilesErrFailsClosed", func(t *testing.T) {
		pc := affectedPullContext(terraformChange, stagingOnlyRuns()...)
		pc.ChangedFilesErrValue = errors.New("failure")

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.NotNil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("baseBranchFileErrFailsClosed", func(t *testing.T) {
		pc := affectedPullContext(terraformChange, stagingOnlyRuns()...)
		pc.BaseBranchFileErrValue = errors.New("failure")

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.NotNil(t, err)
		assert.False(t, actualShouldMerge)
	})

	t.Run("noDiggerChecksSkipsDiggerConfigShouldMerge", func(t *testing.T) {
		pc := affectedPullContext(terraformChange,
			pull.CheckRun{Name: "build", AppSlug: "github-actions", Conclusion: "success"},
		)
		pc.ChangedFilesErrValue = errors.New("changed files must not be read without Digger checks")
		pc.BaseBranchFileErrValue = errors.New("digger.yml must not be read without Digger checks")

		actualShouldMerge, err := ShouldMergePR(ctx, pc, diggerConfig)

		require.Nil(t, err)
		assert.True(t, actualShouldMerge)
	})

	t.Run("settingOffSkipsDiggerReadsShouldMerge", func(t *testing.T) {
		settingOff := diggerConfig
		settingOff.RequireDiggerProjectApplies = false
		pc := affectedPullContext(terraformChange, stagingOnlyRuns()...)
		pc.CheckRunsErrValue = errors.New("check runs must not be read when the setting is off")
		pc.ChangedFilesErrValue = errors.New("changed files must not be read when the setting is off")
		pc.BaseBranchFileErrValue = errors.New("digger.yml must not be read when the setting is off")

		actualShouldMerge, err := ShouldMergePR(ctx, pc, settingOff)

		require.Nil(t, err)
		assert.True(t, actualShouldMerge)
	})
}

func TestAffectedDiggerProjects(t *testing.T) {
	stagingAndProduction := []diggerProject{
		{Name: "staging", Dir: "terraform"},
		{Name: "production", Dir: "terraform"},
	}
	eksProjects := []diggerProject{
		{Name: "eks-staging", Dir: "eks", IncludePatterns: []string{"modules/eks/**"}},
		{Name: "eks-production", Dir: "eks", IncludePatterns: []string{"modules/eks/**"}},
	}
	rootProjects := []diggerProject{
		{Name: "dev", Dir: "."},
		{Name: "staging", Dir: "."},
		{Name: "sandbox", Dir: "."},
		{Name: "production", Dir: "."},
	}
	terragruntProjects := []diggerProject{
		{Name: "dns", Dir: "terraform/dns", Terragrunt: true},
	}

	tests := map[string]struct {
		projects     []diggerProject
		changedFiles []string
		expected     []string
	}{
		"fileInProjectDir": {
			projects:     stagingAndProduction,
			changedFiles: []string{"terraform/risk-evaluation-postprocess.tf"},
			expected:     []string{"staging", "production"},
		},
		"fileOutsideProjectDir": {
			projects:     stagingAndProduction,
			changedFiles: []string{"README.md"},
		},
		"fileInProjectDirWithIncludePatterns": {
			projects:     eksProjects,
			changedFiles: []string{"eks/environments/staging/staging.tfvars"},
			expected:     []string{"eks-staging", "eks-production"},
		},
		"fileMatchesIncludePattern": {
			projects:     eksProjects,
			changedFiles: []string{"modules/eks/main.tf"},
			expected:     []string{"eks-staging", "eks-production"},
		},
		"rootDirMatchesEveryFile": {
			projects:     rootProjects,
			changedFiles: []string{"README.md"},
			expected:     []string{"dev", "staging", "sandbox", "production"},
		},
		"terragruntMatchesFileInDir": {
			projects:     terragruntProjects,
			changedFiles: []string{"terraform/dns/terragrunt.hcl"},
			expected:     []string{"dns"},
		},
		"terragruntSkipsSubdirectory": {
			projects:     terragruntProjects,
			changedFiles: []string{"terraform/dns/sub/terragrunt.hcl"},
		},
		"excludePatternWins": {
			projects:     []diggerProject{{Name: "app", Dir: "terraform", ExcludePatterns: []string{"terraform/docs/**"}}},
			changedFiles: []string{"terraform/docs/x.md"},
		},
		"relativeIncludePatternJoinsDir": {
			projects:     []diggerProject{{Name: "app", Dir: "terraform/app", IncludePatterns: []string{"./../modules/**"}}},
			changedFiles: []string{"terraform/modules/x.tf"},
			expected:     []string{"app"},
		},
		"renamedFileMatchesPreviousName": {
			projects:     []diggerProject{{Name: "app", Dir: "terraform"}},
			changedFiles: []string{"docs/old.tf", "terraform/old.tf"},
			expected:     []string{"app"},
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			actual, err := affectedDiggerProjects(test.projects, test.changedFiles)

			require.NoError(t, err)
			assert.Equal(t, test.expected, actual)
		})
	}
}

func TestAffectedDiggerProjectsRejectsBracePatterns(t *testing.T) {
	projects := []diggerProject{
		{Name: "app", Dir: "terraform", IncludePatterns: []string{"terraform/{a,b}/**"}},
	}

	actual, err := affectedDiggerProjects(projects, []string{"terraform/a/main.tf"})

	require.Error(t, err)
	assert.Nil(t, actual)
}

func TestShouldUpdatePR(t *testing.T) {
	ctx := context.Background()
	tests := map[string]struct {
		pullCtx         pulltest.MockPullContext
		updateConfig    UpdateConfig
		expectingUpdate bool
	}{
		// Test default cases and trigger / ignore handling (excluding drafts and required statuses)
		"default": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
			},
			updateConfig:    UpdateConfig{},
			expectingUpdate: false,
		},
		"labelsOnly": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
				LabelValue:   []string{"ignore", "trigger"},
			},
			updateConfig:    UpdateConfig{},
			expectingUpdate: false,
		},
		"ignoreLabelOnly": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
				LabelValue:   []string{"ignore"},
			},
			updateConfig:    UpdateConfig{},
			expectingUpdate: false,
		},
		"triggerLabelOnly": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
				LabelValue:   []string{"trigger"},
			},
			updateConfig:    UpdateConfig{},
			expectingUpdate: false,
		},
		"configOnly": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
			},
			updateConfig: UpdateConfig{
				Ignore: Signals{
					Labels: []string{"ignore"},
				},
				Trigger: Signals{
					Labels: []string{"trigger"},
				},
			},
			expectingUpdate: false,
		},
		"ignoreConfigOnly": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
			},
			updateConfig: UpdateConfig{
				Ignore: Signals{
					Labels: []string{"ignore"},
				},
			},
			expectingUpdate: true,
		},
		"triggerConfigOnly": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
			},
			updateConfig: UpdateConfig{
				Trigger: Signals{
					Labels: []string{"trigger"},
				},
			},
			expectingUpdate: false,
		},
		"ignoreConfigTriggerLabel": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
				LabelValue:   []string{"trigger"},
			},
			updateConfig: UpdateConfig{
				Ignore: Signals{
					Labels: []string{"ignore"},
				},
			},
			expectingUpdate: true,
		},
		"triggerConfigIgnoreLabel": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
				LabelValue:   []string{"ignore"},
			},
			updateConfig: UpdateConfig{
				Trigger: Signals{
					Labels: []string{"trigger"},
				},
			},
			expectingUpdate: false,
		},
		"ignored": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
				LabelValue:   []string{"ignore"},
			},
			updateConfig: UpdateConfig{
				Ignore: Signals{
					Labels: []string{"ignore"},
				},
			},
			expectingUpdate: false,
		},
		"triggered": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
				LabelValue:   []string{"trigger"},
			},
			updateConfig: UpdateConfig{
				Trigger: Signals{
					Labels: []string{"trigger"},
				},
			},
			expectingUpdate: true,
		},
		"ignoredAndTriggered": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
				LabelValue:   []string{"ignore", "trigger"},
			},
			updateConfig: UpdateConfig{
				Ignore: Signals{
					Labels: []string{"ignore"},
				},
				Trigger: Signals{
					Labels: []string{"trigger"},
				},
			},
			expectingUpdate: false,
		},
		"triggeredWithIgnoreConfig": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
				LabelValue:   []string{"trigger"},
			},
			updateConfig: UpdateConfig{
				Ignore: Signals{
					Labels: []string{"ignore"},
				},
				Trigger: Signals{
					Labels: []string{"trigger"},
				},
			},
			expectingUpdate: true,
		},
		"ignoredWithTriggerConfig": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
				LabelValue:   []string{"ignore"},
			},
			updateConfig: UpdateConfig{
				Ignore: Signals{
					Labels: []string{"ignore"},
				},
				Trigger: Signals{
					Labels: []string{"trigger"},
				},
			},
			expectingUpdate: false,
		},
		"triggeredWithIgnoreLabel": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
				LabelValue:   []string{"trigger", "ignore"},
			},
			updateConfig: UpdateConfig{
				Trigger: Signals{
					Labels: []string{"trigger"},
				},
			},
			expectingUpdate: true,
		},
		"ignoredWithTriggerLabel": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
				LabelValue:   []string{"ignore", "trigger"},
			},
			updateConfig: UpdateConfig{
				Ignore: Signals{
					Labels: []string{"ignore"},
				},
			},
			expectingUpdate: false,
		},
		// Test ignore draft handling
		"defaultDraft": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: true,
			},
			updateConfig:    UpdateConfig{},
			expectingUpdate: false,
		},
		"ignoredDraft": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: true,
				LabelValue:   []string{"ignore"},
			},
			updateConfig: UpdateConfig{
				Ignore: Signals{
					Labels: []string{"ignore"},
				},
			},
			expectingUpdate: false,
		},
		"triggeredDraft": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: true,
				LabelValue:   []string{"trigger"},
			},
			updateConfig: UpdateConfig{
				Trigger: Signals{
					Labels: []string{"trigger"},
				},
			},
			expectingUpdate: true,
		},
		"ignoreDraftsDraft": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: true,
			},
			updateConfig: UpdateConfig{
				IgnoreDrafts: new(true),
			},
			expectingUpdate: false,
		},
		"ignoreDraftsNonDraft": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
			},
			updateConfig: UpdateConfig{
				IgnoreDrafts: new(true),
			},
			expectingUpdate: true,
		},
		"ignoreDraftsAndTriggeredDraft": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: true,
				LabelValue:   []string{"trigger"},
			},
			updateConfig: UpdateConfig{
				IgnoreDrafts: new(true),
				Trigger: Signals{
					Labels: []string{"trigger"},
				},
			},
			expectingUpdate: true,
		},
		"ignoreDraftsAndTriggeredNonDraft": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
				LabelValue:   []string{"trigger"},
			},
			updateConfig: UpdateConfig{
				IgnoreDrafts: new(true),
				Trigger: Signals{
					Labels: []string{"trigger"},
				},
			},
			expectingUpdate: true,
		},
		"ignoreDraftsAndIgnoredDraft": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: true,
				LabelValue:   []string{"ignore"},
			},
			updateConfig: UpdateConfig{
				IgnoreDrafts: new(true),
				Ignore: Signals{
					Labels: []string{"ignore"},
				},
			},
			expectingUpdate: false,
		},
		"ignoreDraftsAndIgnoredNonDraft": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
				LabelValue:   []string{"ignore"},
			},
			updateConfig: UpdateConfig{
				IgnoreDrafts: new(true),
				Ignore: Signals{
					Labels: []string{"ignore"},
				},
			},
			expectingUpdate: false,
		},
		"ignoreDraftsTriggeredAndIgnoredDraft": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: true,
				LabelValue:   []string{"ignore", "trigger"},
			},
			updateConfig: UpdateConfig{
				IgnoreDrafts: new(true),
				Ignore: Signals{
					Labels: []string{"ignore"},
				},
				Trigger: Signals{
					Labels: []string{"trigger"},
				},
			},
			expectingUpdate: false,
		},
		"ignoreDraftsTriggeredAndIgnoredNonDraft": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: false,
				LabelValue:   []string{"ignore", "trigger"},
			},
			updateConfig: UpdateConfig{
				IgnoreDrafts: new(true),
				Ignore: Signals{
					Labels: []string{"ignore"},
				},
				Trigger: Signals{
					Labels: []string{"trigger"},
				},
			},
			expectingUpdate: false,
		},
		"ignoreDraftsAndIgnoreConfigOnly": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: true,
			},
			updateConfig: UpdateConfig{
				IgnoreDrafts: new(true),
				Ignore: Signals{
					Labels: []string{"ignore"},
				},
			},
			expectingUpdate: false,
		},
		"ignoreDraftsAndTriggerConfigOnly": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue: true,
			},
			updateConfig: UpdateConfig{
				IgnoreDrafts: new(true),
				Trigger: Signals{
					Labels: []string{"trigger"},
				},
			},
			expectingUpdate: false,
		},
		// Test required statuses handling
		"statusesOnly": {
			pullCtx: pulltest.MockPullContext{
				SuccessStatusesValue: []string{"status1", "status2"},
			},
			updateConfig:    UpdateConfig{},
			expectingUpdate: false,
		},
		"fulfilledStatuses": {
			pullCtx: pulltest.MockPullContext{
				SuccessStatusesValue: []string{"status1", "status2"},
			},
			updateConfig: UpdateConfig{
				RequiredStatuses: []string{"status1", "status2"},
			},
			expectingUpdate: true,
		},
		"missingStatuses": {
			pullCtx: pulltest.MockPullContext{
				SuccessStatusesValue: []string{"status1"},
			},
			updateConfig: UpdateConfig{
				RequiredStatuses: []string{"status1", "status2"},
			},
			expectingUpdate: false,
		},
		"fulfilledTravisCIStatuses": {
			pullCtx: pulltest.MockPullContext{
				SuccessStatusesValue: []string{"status1", "continuous-integration/travis-ci"},
			},
			updateConfig: UpdateConfig{
				RequiredStatuses: []string{"status1", "continuous-integration/travis-ci"},
			},
			expectingUpdate: true,
		},
		"missingTravisCIStatuses": {
			pullCtx: pulltest.MockPullContext{
				SuccessStatusesValue: []string{"status1"},
			},
			updateConfig: UpdateConfig{
				RequiredStatuses: []string{"status1", "continuous-integration/travis-ci"},
			},
			expectingUpdate: false,
		},
		"triggeredMissingStatuses": {
			pullCtx: pulltest.MockPullContext{
				LabelValue:           []string{"trigger"},
				SuccessStatusesValue: []string{"status1", "status2"},
			},
			updateConfig: UpdateConfig{
				RequiredStatuses: []string{"status1"},
				Trigger: Signals{
					Labels: []string{"trigger"},
				},
			},
			expectingUpdate: true,
		},
		"ignoredMissingStatuses": {
			pullCtx: pulltest.MockPullContext{
				LabelValue:           []string{"ignore"},
				SuccessStatusesValue: []string{"status1", "status2"},
			},
			updateConfig: UpdateConfig{
				RequiredStatuses: []string{"status1"},
				Ignore: Signals{
					Labels: []string{"ignore"},
				},
			},
			expectingUpdate: false,
		},
		"triggeredAndIgnoredMissingStatuses": {
			pullCtx: pulltest.MockPullContext{
				LabelValue:           []string{"trigger", "ignore"},
				SuccessStatusesValue: []string{"status1", "status2"},
			},
			updateConfig: UpdateConfig{
				RequiredStatuses: []string{"status1"},
				Trigger: Signals{
					Labels: []string{"trigger"},
				},
				Ignore: Signals{
					Labels: []string{"ignore"},
				},
			},
			expectingUpdate: false,
		},
		"triggeredFulfilledStatuses": {
			pullCtx: pulltest.MockPullContext{
				LabelValue:           []string{"trigger"},
				SuccessStatusesValue: []string{"status1", "status2"},
			},
			updateConfig: UpdateConfig{
				RequiredStatuses: []string{"status1", "status2"},
				Trigger: Signals{
					Labels: []string{"trigger"},
				},
			},
			expectingUpdate: true,
		},
		"ignoredFulfilledStatuses": {
			pullCtx: pulltest.MockPullContext{
				LabelValue:           []string{"ignore"},
				SuccessStatusesValue: []string{"status1", "status2"},
			},
			updateConfig: UpdateConfig{
				RequiredStatuses: []string{"status1", "status2"},
				Ignore: Signals{
					Labels: []string{"ignore"},
				},
			},
			expectingUpdate: false,
		},
		"triggeredAndIgnoredFulfilledStatuses": {
			pullCtx: pulltest.MockPullContext{
				LabelValue:           []string{"trigger", "ignore"},
				SuccessStatusesValue: []string{"status1", "status2"},
			},
			updateConfig: UpdateConfig{
				RequiredStatuses: []string{"status1", "status2"},
				Trigger: Signals{
					Labels: []string{"trigger"},
				},
				Ignore: Signals{
					Labels: []string{"ignore"},
				},
			},
			expectingUpdate: false,
		},
		"missingStatusesDraft": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue:         true,
				SuccessStatusesValue: []string{"status1"},
			},
			updateConfig: UpdateConfig{
				RequiredStatuses: []string{"status1", "status2"},
			},
			expectingUpdate: false,
		},
		"missingStatusesIgnoreDraftDraft": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue:         true,
				SuccessStatusesValue: []string{"status1"},
			},
			updateConfig: UpdateConfig{
				IgnoreDrafts:     new(true),
				RequiredStatuses: []string{"status1", "status2"},
			},
			expectingUpdate: false,
		},
		"fulfilledStatusesIgnoreDraftDraft": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue:         true,
				SuccessStatusesValue: []string{"status1", "status2"},
			},
			updateConfig: UpdateConfig{
				IgnoreDrafts:     new(true),
				RequiredStatuses: []string{"status1", "status2"},
			},
			expectingUpdate: false,
		},
		"missingStatusesIgnoreDraftNonDraft": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue:         false,
				SuccessStatusesValue: []string{"status1"},
			},
			updateConfig: UpdateConfig{
				IgnoreDrafts:     new(true),
				RequiredStatuses: []string{"status1", "status2"},
			},
			expectingUpdate: false,
		},
		"fulfilledStatusesIgnoreDraftNonDraft": {
			pullCtx: pulltest.MockPullContext{
				IsDraftValue:         false,
				SuccessStatusesValue: []string{"status1", "status2"},
			},
			updateConfig: UpdateConfig{
				IgnoreDrafts:     new(true),
				RequiredStatuses: []string{"status1", "status2"},
			},
			expectingUpdate: true,
		},
		// Test error handling
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			updating, err := ShouldUpdatePR(ctx, &test.pullCtx, test.updateConfig)
			require.NoError(t, err)
			msg := fmt.Sprintf("case %s - pullCtx %+v updateConfig %+v -> expectingUpdate=%t",
				name, test.pullCtx, test.updateConfig, test.expectingUpdate)
			require.Equal(t, test.expectingUpdate, updating, msg)
		})
	}
}
