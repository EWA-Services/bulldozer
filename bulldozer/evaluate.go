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
	"path"
	"regexp"
	"strings"

	"github.com/palantir/bulldozer/pull"
	"github.com/pkg/errors"
	"github.com/rs/zerolog"
	"gopkg.in/yaml.v2"
)

var dependencyPullRequestTitlePattern = regexp.MustCompile(`^[a-z]+\(deps(-dev)?\)!?:|^[Bb]ump \S+ from v?\d+(\.\d+)*([+-]\S+)? to v?\d+(\.\d+)*([+-]\S+)?( in /.*)?$|^[Bb]ump the \S+ group( across [0-9]+ director(y|ies)| in /\S+)? with [0-9]+ updates?$`)

// IsPRIgnored returns true if the PR is identified as ignored,
// false otherwise. Additionally, a description of the reason will be returned.
func IsPRIgnored(ctx context.Context, pullCtx pull.Context, config Signals) (bool, string, error) {
	matches, reason, err := config.MatchesAny(ctx, pullCtx, "ignored")
	if err != nil {
		// ignore must always fail closed (matches on error)
		return true, reason, err
	}
	return matches, reason, err
}

// IsPRTriggered returns true if the PR is identified as triggered,
// false otherwise. Additionally, a description of the reason will be returned.
func IsPRTriggered(ctx context.Context, pullCtx pull.Context, config Signals) (bool, string, error) {
	matches, reason, err := config.MatchesAny(ctx, pullCtx, "triggered")
	if err != nil {
		// trigger must always fail closed (no match on error)
		return false, reason, err
	}
	return matches, reason, err
}

// IsMergeMethodTriggered returns true if ALL signals are fully matched,
// false otherwise. Additionally, a description of the reason will be returned.
func IsMergeMethodTriggered(ctx context.Context, pullCtx pull.Context, config Signals) (bool, string, error) {
	matches, reason, err := config.MatchesAll(ctx, pullCtx, "triggered")
	if err != nil {
		// trigger must always fail closed (no match on error)
		return false, reason, err
	}
	return matches, reason, err
}

// statusSetDifference returns all statuses in required that are not in actual,
// accouting for special behavior in GitHub.
func statusSetDifference(required, actual []string) []string {
	// GitHub apparently implements special behavior with required statuses for
	// Travis CI for what I assume are legacy reasons. If travisStatusBase is
	// required, both travisStatusPush and travisStatusPR inherit the required
	// flag. Futher, travisStatusBase is the _only_ status of the three that
	// can be selected as required in the UI; the other two are hidden from
	// users. See issue #190 for more details.
	//
	// To account for this, pretend that travisStatusBase appears as a status
	// if either of the others appear in the actual list.
	const (
		travisStatusBase = "continuous-integration/travis-ci"
		travisStatusPush = "continuous-integration/travis-ci/push"
		travisStatusPR   = "continuous-integration/travis-ci/pr"
	)

	actualSet := make(map[string]struct{})
	for _, s := range actual {
		if s == travisStatusPush || s == travisStatusPR {
			actualSet[travisStatusBase] = struct{}{}
		}
		actualSet[s] = struct{}{}
	}

	seen := make(map[string]struct{})
	var result []string
	for _, s := range required {
		if _, ok := actualSet[s]; !ok {
			if _, alreadySeen := seen[s]; !alreadySeen {
				result = append(result, s)
				seen[s] = struct{}{}
			}
		}
	}
	return result
}

const (
	diggerPlanCheck       = "digger/plan"
	diggerApplyCheck      = "digger/apply"
	diggerPlanSuffix      = "/plan"
	diggerApplySuffix     = "/apply"
	diggerZeroChangeTitle = "0 to create 0 to update 0 to delete"
)

func findDiggerApp(runs []pull.CheckRun) (string, bool) {
	for _, name := range []string{diggerPlanCheck, diggerApplyCheck} {
		for _, run := range runs {
			if run.Name == name {
				return run.AppSlug, true
			}
		}
	}
	return "", false
}

func unappliedDiggerProjects(runs []pull.CheckRun, diggerApp string, affectedProjects []string) []string {
	var projects []string
	seenProjects := make(map[string]bool)
	addProject := func(project string) {
		if !seenProjects[project] {
			seenProjects[project] = true
			projects = append(projects, project)
		}
	}

	successfulApplies := make(map[string]bool)
	zeroChangePlans := make(map[string]bool)
	for _, run := range runs {
		if run.AppSlug != diggerApp || run.Name == diggerPlanCheck || run.Name == diggerApplyCheck {
			continue
		}

		switch {
		case strings.HasSuffix(run.Name, diggerApplySuffix):
			if run.Conclusion == "success" {
				successfulApplies[strings.TrimSuffix(run.Name, diggerApplySuffix)] = true
			}
		case strings.HasSuffix(run.Name, diggerPlanSuffix):
			project := strings.TrimSuffix(run.Name, diggerPlanSuffix)
			addProject(project)
			if run.Conclusion == "success" && run.OutputTitle == diggerZeroChangeTitle {
				zeroChangePlans[project] = true
			}
		}
	}
	for _, project := range affectedProjects {
		addProject(project)
	}

	var unapplied []string
	for _, project := range projects {
		if !successfulApplies[project] && !zeroChangePlans[project] {
			unapplied = append(unapplied, project)
		}
	}
	return unapplied
}

var diggerConfigFiles = []string{"digger.yml", "digger.yaml"}

type diggerConfig struct {
	Projects []diggerProject `yaml:"projects"`
}

type diggerProject struct {
	Name            string   `yaml:"name"`
	Dir             string   `yaml:"dir"`
	IncludePatterns []string `yaml:"include_patterns"`
	ExcludePatterns []string `yaml:"exclude_patterns"`
	Terragrunt      bool     `yaml:"terragrunt"`
}

func findUnappliedDiggerProjects(ctx context.Context, pullCtx pull.Context, mergeConfig MergeConfig) ([]string, error) {
	if !mergeConfig.RequireDiggerProjectApplies {
		return nil, nil
	}

	checkRuns, err := pullCtx.LatestCheckRuns(ctx)
	if err != nil {
		return nil, errors.Wrap(err, "failed to determine Digger project check runs for merge")
	}

	diggerApp, found := findDiggerApp(checkRuns)
	if !found {
		return nil, nil
	}

	projects, found, err := readDiggerProjects(ctx, pullCtx)
	if err != nil {
		return nil, err
	}

	if !found {
		return unappliedDiggerProjects(checkRuns, diggerApp, nil), nil
	}

	changedFiles, err := pullCtx.ChangedFiles(ctx)
	if err != nil {
		return nil, errors.Wrap(err, "failed to determine changed files for Digger projects")
	}

	affectedProjects, err := affectedDiggerProjects(projects, changedFiles)
	if err != nil {
		return nil, err
	}

	return unappliedDiggerProjects(checkRuns, diggerApp, affectedProjects), nil
}

func readDiggerProjects(ctx context.Context, pullCtx pull.Context) ([]diggerProject, bool, error) {
	for _, file := range diggerConfigFiles {
		content, found, err := pullCtx.BaseBranchFile(ctx, file)
		if err != nil {
			return nil, false, errors.Wrapf(err, "failed to read %s from the base branch", file)
		}
		if !found {
			continue
		}

		var config diggerConfig
		if err := yaml.Unmarshal(content, &config); err != nil {
			return nil, false, errors.Wrapf(err, "failed to parse %s from the base branch", file)
		}
		return config.Projects, true, nil
	}
	return nil, false, nil
}

func affectedDiggerProjects(projects []diggerProject, changedFiles []string) ([]string, error) {
	var affected []string
	for _, project := range projects {
		includePatterns := diggerProjectPatterns(project.Dir, project.IncludePatterns)
		excludePatterns := diggerProjectPatterns(project.Dir, project.ExcludePatterns)
		if project.Terragrunt {
			includePatterns = append(includePatterns, path.Join(project.Dir, "*"))
		} else {
			includePatterns = append(includePatterns, path.Join(project.Dir, "**", "*"))
		}

		for _, file := range changedFiles {
			matched, err := matchDiggerPatterns(file, includePatterns, excludePatterns)
			if err != nil {
				return nil, errors.Wrapf(err, "failed to match changed files for Digger project %s", project.Name)
			}
			if matched {
				affected = append(affected, project.Name)
				break
			}
		}
	}
	return affected, nil
}

func diggerProjectPatterns(dir string, patterns []string) []string {
	var result []string
	for _, pattern := range patterns {
		if strings.HasPrefix(pattern, ".") {
			pattern = path.Join(dir, pattern)
		}
		result = append(result, pattern)
	}
	return result
}

func matchDiggerPatterns(file string, includePatterns, excludePatterns []string) (bool, error) {
	file = path.Join("/", file)

	included := false
	for _, pattern := range includePatterns {
		matched, err := matchDiggerPattern(pattern, file)
		if err != nil {
			return false, errors.Wrapf(err, "invalid include pattern %q", pattern)
		}
		if matched {
			included = true
			break
		}
	}
	if !included {
		return false, nil
	}

	for _, pattern := range excludePatterns {
		matched, err := matchDiggerPattern(pattern, file)
		if err != nil {
			return false, errors.Wrapf(err, "invalid exclude pattern %q", pattern)
		}
		if matched {
			return false, nil
		}
	}
	return true, nil
}

func matchDiggerPattern(pattern, file string) (bool, error) {
	if strings.ContainsAny(pattern, "{}") {
		return false, errors.Errorf("unsupported pattern %q", pattern)
	}
	return matchPathSegments(strings.Split(path.Join("/", pattern), "/"), strings.Split(path.Join("/", file), "/"))
}

func matchPathSegments(patterns, names []string) (bool, error) {
	if len(patterns) == 0 {
		return len(names) == 0, nil
	}
	if patterns[0] == "**" {
		for i := 0; i <= len(names); i++ {
			matched, err := matchPathSegments(patterns[1:], names[i:])
			if err != nil || matched {
				return matched, err
			}
		}
		return false, nil
	}
	if len(names) == 0 {
		return false, nil
	}
	matched, err := path.Match(patterns[0], names[0])
	if err != nil || !matched {
		return false, err
	}
	return matchPathSegments(patterns[1:], names[1:])
}

// ShouldMergePR TODO: may want to return a richer type than bool
func ShouldMergePR(ctx context.Context, pullCtx pull.Context, mergeConfig MergeConfig) (bool, error) {
	logger := zerolog.Ctx(ctx)

	if pullCtx.Author() == "dependabot[bot]" || dependencyPullRequestTitlePattern.MatchString(pullCtx.Title()) {
		logger.Info().Msgf("%s is not mergeable because its author or title identifies a dependency update; merge manually", pullCtx.Locator())
		return false, nil
	}

	if mergeConfig.Ignore.Enabled() {
		ignored, reason, err := IsPRIgnored(ctx, pullCtx, mergeConfig.Ignore)
		if err != nil {
			return false, errors.Wrap(err, "failed to determine if pull request is ignored for merge")
		}
		if ignored {
			logger.Debug().Msgf("%s is deemed not mergeable because ignoring is enabled and %s", pullCtx.Locator(), reason)
			return false, nil
		}
	} else {
		logger.Debug().Msg("ignoring for merge is not enabled")
	}

	if mergeConfig.Trigger.Enabled() {
		triggered, reason, err := IsPRTriggered(ctx, pullCtx, mergeConfig.Trigger)
		if err != nil {
			return false, errors.Wrap(err, "failed to determine if pull request is triggered for merge")
		}
		if !triggered {
			logger.Debug().Msgf("%s is deemed not mergeable because triggering is enabled and no trigger signal detected", pullCtx.Locator())
			return false, nil
		}

		logger.Debug().Msgf("%s is triggered for merge because triggering is enabled and %s", pullCtx.Locator(), reason)
	} else {
		logger.Debug().Msg("triggering for merge is not enabled")
	}

	requiredStatuses, err := pullCtx.RequiredStatuses(ctx)
	if err != nil {
		return false, errors.Wrap(err, "failed to determine required Github status checks for merge")
	}
	requiredStatuses = append(requiredStatuses, mergeConfig.RequiredStatuses...)

	if len(requiredStatuses) == 0 && !mergeConfig.AllowMergeWithNoChecks {
		logger.Debug().Msgf("%s has 0 required status checks, but is deemed not mergeable because AllowMergeWithNoChecks is false", pullCtx.Locator())
		return false, nil
	}

	successStatuses, err := pullCtx.CurrentSuccessStatuses(ctx)
	if err != nil {
		return false, errors.Wrap(err, "failed to determine currently successful status checks for merge")
	}

	unsatisfiedStatuses := statusSetDifference(requiredStatuses, successStatuses)
	if len(unsatisfiedStatuses) > 0 {
		logger.Debug().Msgf("%s is deemed not mergeable because of unfulfilled status checks: [%s]", pullCtx.Locator(), strings.Join(unsatisfiedStatuses, ","))
		return false, nil
	}

	unappliedProjects, err := findUnappliedDiggerProjects(ctx, pullCtx, mergeConfig)
	if err != nil {
		return false, err
	}
	if len(unappliedProjects) > 0 {
		logger.Debug().Msgf("%s is deemed not mergeable because of Digger projects without a successful apply: [%s]", pullCtx.Locator(), strings.Join(unappliedProjects, ","))
		return false, nil
	}

	// Ignore required reviews and try a merge (which may fail with a 4XX).
	return true, nil
}

func ShouldUpdatePR(ctx context.Context, pullCtx pull.Context, updateConfig UpdateConfig) (bool, error) {
	logger := zerolog.Ctx(ctx)

	if !updateConfig.Ignore.Enabled() && !updateConfig.Trigger.Enabled() && updateConfig.IgnoreDrafts == nil && len(updateConfig.RequiredStatuses) == 0 {
		return false, nil
	}

	if updateConfig.Ignore.Enabled() {
		ignored, reason, err := IsPRIgnored(ctx, pullCtx, updateConfig.Ignore)
		if err != nil {
			return false, errors.Wrap(err, "failed to determine if pull request is ignored for update")
		}
		if ignored {
			logger.Debug().Msgf("%s is deemed not updateable because ignoring is enabled and %s", pullCtx.Locator(), reason)
			return false, nil
		}
	}

	if updateConfig.Trigger.Enabled() {
		triggered, reason, err := IsPRTriggered(ctx, pullCtx, updateConfig.Trigger)
		if err != nil {
			return false, errors.Wrap(err, "failed to determine if pull request is triggered for update")
		}
		if !triggered {
			logger.Debug().Msgf("%s is deemed not updateable because triggering is enabled and no trigger signal detected", pullCtx.Locator())
			return false, nil
		}

		logger.Debug().Msgf("%s is triggered for update because triggering is enabled and %s", pullCtx.Locator(), reason)
		return true, nil
	}

	if updateConfig.IgnoreDrafts != nil && *updateConfig.IgnoreDrafts && pullCtx.IsDraft(ctx) {
		logger.Debug().Msgf("%s is deemed not updateable because PR is in a draft state", pullCtx.Locator())
		return false, nil
	}

	requiredStatuses := updateConfig.RequiredStatuses

	if len(requiredStatuses) > 0 {
		successStatuses, err := pullCtx.CurrentSuccessStatuses(ctx)
		if err != nil {
			return false, errors.Wrap(err, "failed to determine currently successful status checks for update")
		}

		unsatisfiedStatuses := statusSetDifference(requiredStatuses, successStatuses)
		if len(unsatisfiedStatuses) > 0 {
			logger.Debug().Msgf("%s is deemed not updateable because of unfulfilled status checks: [%s]", pullCtx.Locator(), strings.Join(unsatisfiedStatuses, ","))
			return false, nil
		}
	}

	return true, nil
}
