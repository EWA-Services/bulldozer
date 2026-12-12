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

package handler

import (
	"context"
<<<<<<< HEAD
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/go-github/v93/github"
	"github.com/palantir/go-githubapp/githubapp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

=======
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v2"
)

func TestOpenPRPageSharingOption(t *testing.T) {
	for _, test := range []struct {
		name    string
		config  string
		env     string
		enabled bool
	}{
		{"default", "", "", true},
		{"disabled in config", "disable_share_open_pr_pages: true", "", false},
		{"enabled in config", "disable_share_open_pr_pages: false", "", true},
		{"disabled by environment", "", "true", false},
		{"environment enables sharing", "disable_share_open_pr_pages: true", "false", true},
		{"environment disables sharing", "disable_share_open_pr_pages: false", "true", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			const prefix = "TEST_BULLDOZER_OPTIONS_"
			if test.env != "" {
				t.Setenv(prefix+"DISABLE_SHARE_OPEN_PR_PAGES", test.env)
			}
			var options Options
			require.NoError(t, yaml.UnmarshalStrict([]byte(test.config), &options))
			options.SetValuesFromEnv(prefix)
			assert.Equal(t, test.enabled, options.OpenPRPageSharingEnabled())
		})
	}
}

>>>>>>> upstream/develop
func TestIsPassingCheckConclusion(t *testing.T) {
	for conclusion, expected := range map[string]bool{
		"success":         true,
		"neutral":         true,
		"skipped":         true,
		"failure":         false,
		"cancelled":       false,
		"timed_out":       false,
		"action_required": false,
		"stale":           false,
		"startup_failure": false,
		"":                false,
	} {
		assert.Equal(t, expected, isPassingCheckConclusion(conclusion), conclusion)
	}
}

func TestCheckRunIgnoresNonPassingConclusion(t *testing.T) {
	// A nil ClientCreator would panic if the handler tried to call GitHub.
	h := &CheckRun{}
	payload := []byte(`{
		"action": "completed",
		"check_run": {"conclusion": "failure", "head_sha": "abc", "pull_requests": [{"number": 1}]},
		"repository": {"name": "repo", "owner": {"login": "owner"}},
		"installation": {"id": 1}
	}`)

	require.NoError(t, h.Handle(context.Background(), "check_run", "delivery", payload))
}
<<<<<<< HEAD

func TestCheckRunWithoutPayloadPullRequestsUsesCommitAssociationBeforeBroadList(t *testing.T) {
	const (
		owner = "owner"
		repo  = "repo"
		sha   = "head-sha"
	)

	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.String())
		w.Header().Set("Content-Type", "application/json")

		switch r.URL.Path {
		case fmt.Sprintf("/repos/%s/%s/commits/%s/pulls", owner, repo, sha):
			require.Equal(t, "100", r.URL.Query().Get("per_page"))
			_, err := fmt.Fprint(w, `[]`)
			require.NoError(t, err)
		case fmt.Sprintf("/repos/%s/%s/pulls", owner, repo):
			require.Equal(t, "open", r.URL.Query().Get("state"))
			require.Equal(t, "100", r.URL.Query().Get("per_page"))
			_, err := fmt.Fprint(w, `[]`)
			require.NoError(t, err)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	baseURL := server.URL + "/"
	client, err := github.NewClient(github.WithURLs(&baseURL, nil))
	require.NoError(t, err)

	payload, err := json.Marshal(&github.CheckRunEvent{
		Action: new("completed"),
		CheckRun: &github.CheckRun{
			Conclusion: new("success"),
			HeadSHA:    new(sha),
		},
		Installation: &github.Installation{ID: new(int64(123))},
		Repo: &github.Repository{
			Name: new(repo),
			Owner: &github.User{
				Login: new(owner),
			},
		},
	})
	require.NoError(t, err)

	handler := &CheckRun{Base: Base{ClientCreator: &testClientCreator{client: client}}}
	require.NoError(t, handler.Handle(context.Background(), "check_run", "delivery-id", payload))

	require.Equal(t, []string{
		"/repos/owner/repo/commits/head-sha/pulls?per_page=100",
		"/repos/owner/repo/pulls?per_page=100&state=open",
	}, requests)
}

type testClientCreator struct {
	githubapp.ClientCreator
	client *github.Client
}

func (c *testClientCreator) NewInstallationClient(installationID int64) (*github.Client, error) {
	return c.client, nil
}

var _ githubapp.ClientCreator = &testClientCreator{}
=======
>>>>>>> upstream/develop
