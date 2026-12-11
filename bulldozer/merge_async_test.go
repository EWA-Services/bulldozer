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

package bulldozer

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-github/v93/github"
	"github.com/palantir/bulldozer/pull"
	"github.com/palantir/bulldozer/pull/pulltest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const stackedHeadSHA = "7c8b7cb80b570041c0f30441ea14ff1a3f1a4e48"

type fakeStackedGitHub struct {
	t             *testing.T
	defaultBranch string
	submitStatus  int
	submitBody    string
	pollBodies    []string

	mu         sync.Mutex
	asyncBody  map[string]any
	asyncCalls int
	polls      int
}

func (f *fakeStackedGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")

	path := strings.TrimPrefix(r.URL.Path, "/api/v3")
	switch {
	case r.Method == http.MethodPut && path == "/repos/o/r/pulls/1/merge":
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"Merging stacked PRs via this endpoint is not supported. Use the asynchronous merge endpoint instead."}`))
	case r.Method == http.MethodGet && path == "/repos/o/r":
		_, _ = w.Write([]byte(`{"default_branch":"` + f.defaultBranch + `"}`))
	case r.Method == http.MethodPut && path == "/repos/o/r/pulls/1/merge-async":
		f.asyncCalls++
		if err := json.NewDecoder(r.Body).Decode(&f.asyncBody); err != nil {
			f.t.Errorf("decode merge-async body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(f.submitStatus)
		_, _ = w.Write([]byte(f.submitBody))
	case r.Method == http.MethodGet && path == "/repos/o/r/pulls/1/merge-async/req-1":
		body := f.pollBodies[min(f.polls, len(f.pollBodies)-1)]
		f.polls++
		_, _ = w.Write([]byte(body))
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func runStackedMerge(t *testing.T, fake *fakeStackedGitHub, base string) (merged, retry bool) {
	t.Helper()
	asyncMergePollInterval = time.Millisecond
	t.Cleanup(func() { asyncMergePollInterval = 2 * time.Second })

	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	client, err := github.NewClient(github.WithEnterpriseURLs(srv.URL, srv.URL))
	require.NoError(t, err)

	pullCtx := &pulltest.MockPullContext{
		OwnerValue:      "o",
		RepoValue:       "r",
		NumberValue:     1,
		HeadSHAValue:    stackedHeadSHA,
		BranchBase:      base,
		MergeStateValue: &pull.MergeState{Mergeable: new(true)},
	}
	msg := CommitMessage{Title: "refactor: Remove replaced AMS telemetry [ENG-3234]", Message: "PR body"}
	return attemptMerge(context.Background(), pullCtx, NewGitHubMerger(client), SquashAndMerge, msg)
}

func TestStackedPullRequestMergesThroughAsyncEndpoint(t *testing.T) {
	fake := &fakeStackedGitHub{
		t:             t,
		defaultBranch: "main",
		submitStatus:  http.StatusAccepted,
		submitBody:    `{"status":"pending","details":{"uuid":"req-1"}}`,
		pollBodies: []string{
			`{"status":"pending","details":{"uuid":"req-1"}}`,
			`{"status":"merged","details":{"sha":"abc123"}}`,
		},
	}

	merged, retry := runStackedMerge(t, fake, "main")

	assert.True(t, merged)
	assert.False(t, retry)
	assert.Equal(t, 2, fake.polls, "must poll until GitHub reports the merge")
	assert.Equal(t, map[string]any{
		"commit_title":   "refactor: Remove replaced AMS telemetry [ENG-3234]",
		"commit_message": "PR body",
		"sha":            stackedHeadSHA,
		"merge_method":   "squash",
		"merge_action":   "direct_merge",
	}, fake.asyncBody)
}

func TestStackedPullRequestJoinsPendingAsyncMerge(t *testing.T) {
	fake := &fakeStackedGitHub{
		t:             t,
		defaultBranch: "main",
		submitStatus:  http.StatusConflict,
		submitBody:    `{"details":{"uuid":"req-1"}}`,
		pollBodies:    []string{`{"status":"merged","details":{"sha":"abc123"}}`},
	}

	merged, _ := runStackedMerge(t, fake, "main")

	assert.True(t, merged, "a pending request from an earlier attempt must be followed, not treated as a failure")
}

func TestStackedPullRequestAboveOpenPullRequestIsNotMerged(t *testing.T) {
	fake := &fakeStackedGitHub{t: t, defaultBranch: "main"}

	merged, retry := runStackedMerge(t, fake, "feature-bottom")

	assert.False(t, merged)
	assert.False(t, retry)
	assert.Zero(t, fake.asyncCalls, "async merge would also merge the unevaluated pull request below")
}

func TestFailedAsyncMergeIsNotRetried(t *testing.T) {
	fake := &fakeStackedGitHub{
		t:             t,
		defaultBranch: "main",
		submitStatus:  http.StatusAccepted,
		submitBody:    `{"status":"pending","details":{"uuid":"req-1"}}`,
		pollBodies:    []string{`{"status":"failed","details":{"message":"Head branch was modified"}}`},
	}

	merged, retry := runStackedMerge(t, fake, "main")

	assert.False(t, merged)
	assert.False(t, retry, "the new head triggers its own evaluation")
}

func TestAsyncMergeConflictWithoutPendingRequestIsNotRetried(t *testing.T) {
	fake := &fakeStackedGitHub{
		t:             t,
		defaultBranch: "main",
		submitStatus:  http.StatusConflict,
		submitBody:    `{"message":"Head branch was modified"}`,
	}

	merged, retry := runStackedMerge(t, fake, "main")

	assert.False(t, merged)
	assert.False(t, retry)
	assert.Zero(t, fake.polls)
}

func TestOtherForbiddenErrorIsNotStackedRejection(t *testing.T) {
	err := github.CheckResponse(&http.Response{
		StatusCode: http.StatusForbidden,
		Body:       io.NopCloser(strings.NewReader(`{"message":"Resource not accessible by integration"}`)),
	})

	assert.False(t, isStackedPullRequestRejection(err))
}

func TestAsyncMergeResponseWithoutStatusIsRetried(t *testing.T) {
	fake := &fakeStackedGitHub{
		t:             t,
		defaultBranch: "main",
		submitStatus:  http.StatusAccepted,
		submitBody:    `{"details":{"uuid":"req-1"}}`,
	}

	merged, retry := runStackedMerge(t, fake, "main")

	assert.False(t, merged)
	assert.True(t, retry)
	assert.Zero(t, fake.polls)
}
