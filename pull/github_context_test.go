// Copyright 2026 Palantir Technologies, Inc.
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

package pull

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/go-github/v93/github"
	"github.com/palantir/go-baseapp/baseapp"
	"github.com/rcrowley/go-metrics"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGithubContextRequiredStatusesUsesRulesetsFirst(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/repo/rules/branches/main":
			w.Header().Set("Content-Type", "application/json")
			mustWriteString(t, w, `[{"type":"required_status_checks","ruleset_source_type":"Repository","ruleset_source":"repo","ruleset_id":1,"parameters":{"required_status_checks":[{"context":"ci/build"},{"context":"ci/lint"},{"context":"ci/build"}],"strict_required_status_checks_policy":true}}]`)
		case "/repos/owner/repo/branches/main/protection":
			t.Fatalf("branch protection fallback should not be called when rulesets return required checks")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ghc, ctx, registry := newTestGithubContext(t, server)

	statuses, err := ghc.RequiredStatuses(ctx)

	require.NoError(t, err)
	assert.Equal(t, []string{"ci/build", "ci/lint"}, statuses)
	assertCounterCount(t, registry, requiredStatusesSourceRulesetsKey, 1)
	assertCounterCount(t, registry, requiredStatusesTotalRulesetsKey, 2)
	assertCounterCount(t, registry, requiredStatusesSourceBranchProtectionKey, 0)
	assertCounterCount(t, registry, requiredStatusesRulesetsFallbackEmptyKey, 0)
}

func TestGithubContextRequiredStatusesFallsBackOnForbiddenRulesets(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/repos/owner/repo/rules/branches/main":
			w.WriteHeader(http.StatusForbidden)
			mustWriteString(t, w, `{"message":"forbidden"}`)
		case "/repos/owner/repo/branches/main/protection":
			mustWriteString(t, w, `{"required_status_checks":{"strict":false,"contexts":["ci/legacy"]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ghc, ctx, registry := newTestGithubContext(t, server)

	statuses, err := ghc.RequiredStatuses(ctx)

	require.NoError(t, err)
	assert.Equal(t, []string{"ci/legacy"}, statuses)
	assertCounterCount(t, registry, requiredStatusesSourceBranchProtectionKey, 1)
	assertCounterCount(t, registry, requiredStatusesTotalBranchProtectionKey, 1)
	assertCounterCount(t, registry, requiredStatusesRulesetsFallbackForbiddenKey, 1)
}

func TestGithubContextRequiredStatusesFallsBackToBranchProtectionChecks(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/repos/owner/repo/rules/branches/main":
			mustWriteString(t, w, `[]`)
		case "/repos/owner/repo/branches/main/protection":
			mustWriteString(t, w, `{"required_status_checks":{"strict":false,"checks":[{"context":"ci/check"},{"context":"ci/check"}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ghc, ctx, registry := newTestGithubContext(t, server)

	statuses, err := ghc.RequiredStatuses(ctx)

	require.NoError(t, err)
	assert.Equal(t, []string{"ci/check"}, statuses)
	assertCounterCount(t, registry, requiredStatusesSourceBranchProtectionKey, 1)
	assertCounterCount(t, registry, requiredStatusesTotalBranchProtectionKey, 1)
	assertCounterCount(t, registry, requiredStatusesRulesetsFallbackEmptyKey, 1)
}

func TestGithubContextRequiredStatusesRecordsNoChecksWhenBothSourcesEmpty(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case "/repos/owner/repo/rules/branches/main":
			w.WriteHeader(http.StatusNotFound)
			mustWriteString(t, w, `{"message":"not found"}`)
		case "/repos/owner/repo/branches/main/protection":
			mustWriteString(t, w, `{}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ghc, ctx, registry := newTestGithubContext(t, server)

	statuses, err := ghc.RequiredStatuses(ctx)

	require.NoError(t, err)
	assert.Nil(t, statuses)
	assertCounterCount(t, registry, requiredStatusesSourceNoneKey, 1)
	assertCounterCount(t, registry, requiredStatusesRulesetsFallbackNotFoundKey, 1)
}

func TestGithubContextLatestCheckRunsRequestsLatestFilter(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/repo/commits/head-sha/check-runs":
			requests++
			assert.Equal(t, "latest", r.URL.Query().Get("filter"))
			w.Header().Set("Content-Type", "application/json")
			mustWriteString(t, w, `{"total_count":2,"check_runs":[`+
				`{"name":"production/plan","conclusion":"success","app":{"slug":"digger"},"output":{"title":"1 to create 3 to update 0 to delete"}},`+
				`{"name":"production/apply","conclusion":"success","app":{"slug":"digger"},"output":{"title":"Apply succeeded"}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ghc, ctx, _ := newTestGithubContext(t, server)

	runs, err := ghc.LatestCheckRuns(ctx)

	require.NoError(t, err)
	assert.Equal(t, 1, requests)
	assert.Equal(t, []CheckRun{
		{Name: "production/plan", AppSlug: "digger", Conclusion: "success", OutputTitle: "1 to create 3 to update 0 to delete"},
		{Name: "production/apply", AppSlug: "digger", Conclusion: "success", OutputTitle: "Apply succeeded"},
	}, runs)
}

func TestGithubContextLatestCheckRunsReadsAllPagesOnce(t *testing.T) {
	requests := 0
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/repo/commits/head-sha/check-runs":
			requests++
			assert.Equal(t, "latest", r.URL.Query().Get("filter"))
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("page") == "2" {
				mustWriteString(t, w, `{"total_count":2,"check_runs":[`+
					`{"name":"production/apply","conclusion":"success","app":{"slug":"digger"},"output":{"title":"Apply succeeded"}}]}`)
				return
			}
			w.Header().Set("Link", fmt.Sprintf(`<%s/repos/owner/repo/commits/head-sha/check-runs?filter=latest&per_page=100&page=2>; rel="next"`, server.URL))
			mustWriteString(t, w, `{"total_count":2,"check_runs":[`+
				`{"name":"production/plan","conclusion":"success","app":{"slug":"digger"},"output":{"title":"1 to create 3 to update 0 to delete"}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ghc, ctx, _ := newTestGithubContext(t, server)

	runs, err := ghc.LatestCheckRuns(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, requests)
	assert.Equal(t, []CheckRun{
		{Name: "production/plan", AppSlug: "digger", Conclusion: "success", OutputTitle: "1 to create 3 to update 0 to delete"},
		{Name: "production/apply", AppSlug: "digger", Conclusion: "success", OutputTitle: "Apply succeeded"},
	}, runs)

	cachedRuns, err := ghc.LatestCheckRuns(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, requests)
	assert.Equal(t, runs, cachedRuns)
}

func TestGithubContextChangedFilesReadsAllPagesAndPreviousNames(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/repo/pulls/1/files":
			assert.Equal(t, "100", r.URL.Query().Get("per_page"))
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("page") == "2" {
				mustWriteString(t, w, `[{"filename":"docs/old.tf","previous_filename":"terraform/old.tf","status":"renamed"}]`)
				return
			}
			w.Header().Set("Link", fmt.Sprintf(`<%s/repos/owner/repo/pulls/1/files?per_page=100&page=2>; rel="next"`, server.URL))
			mustWriteString(t, w, `[{"filename":"terraform/main.tf","status":"modified"}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ghc, ctx, _ := newTestGithubContext(t, server)
	ghc.pr.ChangedFiles = github.Ptr(2)

	files, err := ghc.ChangedFiles(ctx)

	require.NoError(t, err)
	assert.Equal(t, []string{"terraform/main.tf", "docs/old.tf", "terraform/old.tf"}, files)
}

func TestGithubContextChangedFilesFailsWhenListIsIncomplete(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/repo/pulls/1/files":
			w.Header().Set("Content-Type", "application/json")
			mustWriteString(t, w, `[{"filename":"terraform/main.tf","status":"modified"},{"filename":"terraform/vars.tf","status":"modified"}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ghc, ctx, _ := newTestGithubContext(t, server)
	ghc.pr.ChangedFiles = github.Ptr(3)

	files, err := ghc.ChangedFiles(ctx)

	require.Error(t, err)
	assert.Nil(t, files)
	assert.Nil(t, ghc.changedFiles)
}

func TestGithubContextChangedFilesGetsCountWhenPullRequestHasNone(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/owner/repo/pulls/1/files":
			mustWriteString(t, w, `[{"filename":"terraform/main.tf","status":"modified"}]`)
		case "/repos/owner/repo/pulls/1":
			mustWriteString(t, w, `{"number":1,"changed_files":3}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ghc, ctx, _ := newTestGithubContext(t, server)

	files, err := ghc.ChangedFiles(ctx)

	require.Error(t, err)
	assert.Nil(t, files)
	assert.Nil(t, ghc.changedFiles)
}

func TestGithubContextChangedFilesPassesWhenFetchedCountMatches(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/owner/repo/pulls/1/files":
			mustWriteString(t, w, `[{"filename":"terraform/main.tf","status":"modified"}]`)
		case "/repos/owner/repo/pulls/1":
			requests++
			mustWriteString(t, w, `{"number":1,"changed_files":1}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ghc, ctx, _ := newTestGithubContext(t, server)

	files, err := ghc.ChangedFiles(ctx)

	require.NoError(t, err)
	assert.Equal(t, 1, requests)
	assert.Equal(t, []string{"terraform/main.tf"}, files)
}

func TestGithubContextChangedFilesFailsWhenCountLookupFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/repo/pulls/1/files":
			w.Header().Set("Content-Type", "application/json")
			mustWriteString(t, w, `[{"filename":"terraform/main.tf","status":"modified"}]`)
		case "/repos/owner/repo/pulls/1":
			http.Error(w, "boom", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ghc, ctx, _ := newTestGithubContext(t, server)

	files, err := ghc.ChangedFiles(ctx)

	require.Error(t, err)
	assert.Nil(t, files)
	assert.Nil(t, ghc.changedFiles)
}

func TestGithubContextBaseBranchFileReadsBaseRef(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/repo/contents/digger.yml":
			assert.Equal(t, "main", r.URL.Query().Get("ref"))
			w.Header().Set("Content-Type", "application/json")
			mustWriteString(t, w, `{"type":"file","encoding":"base64","content":"cHJvamVjdHM6IFtdCg=="}`)
		case "/repos/owner/repo/contents/digger.yaml":
			assert.Equal(t, "main", r.URL.Query().Get("ref"))
			http.NotFound(w, r)
		default:
			t.Fatalf("unexpected request to %s", r.URL.Path)
		}
	}))
	defer server.Close()

	ghc, ctx, _ := newTestGithubContext(t, server)

	content, found, err := ghc.BaseBranchFile(ctx, "digger.yml")
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, "projects: []\n", string(content))

	content, found, err = ghc.BaseBranchFile(ctx, "digger.yaml")
	require.NoError(t, err)
	assert.False(t, found)
	assert.Nil(t, content)
}

func TestGithubContextBaseBranchFileReturnsOtherErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer server.Close()

	ghc, ctx, _ := newTestGithubContext(t, server)

	_, found, err := ghc.BaseBranchFile(ctx, "digger.yml")

	require.Error(t, err)
	assert.False(t, found)
}

func newTestGithubContext(t *testing.T, server *httptest.Server) (*GithubContext, context.Context, metrics.Registry) {
	t.Helper()

	baseURL := server.URL + "/"
	client, err := github.NewClient(github.WithURLs(&baseURL, nil))
	require.NoError(t, err)

	pr := &github.PullRequest{
		Number: new(1),
		Base: &github.PullRequestBranch{
			Ref: new("main"),
			Repo: &github.Repository{
				Name:  new("repo"),
				Owner: &github.User{Login: new("owner")},
			},
		},
		Head: &github.PullRequestBranch{
			SHA: new("head-sha"),
		},
	}

	registry := metrics.NewPrefixedRegistry("bulldozer.")
	ctx := baseapp.WithMetricsCtx(context.Background(), registry)

	return NewGithubContext(client, pr).(*GithubContext), ctx, registry
}

func assertCounterCount(t *testing.T, registry metrics.Registry, key string, expected int64) {
	t.Helper()

	metric := registry.Get(key)
	if expected == 0 {
		if metric == nil {
			return
		}
	}

	counter, ok := metric.(metrics.Counter)
	require.Truef(t, ok, "metric %s is not a counter", key)
	assert.Equal(t, expected, counter.Count(), "unexpected counter value for %s", key)
}

func mustWriteString(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()

	_, err := fmt.Fprint(w, body)
	require.NoError(t, err)
}
