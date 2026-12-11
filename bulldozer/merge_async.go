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
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"
	"github.com/palantir/bulldozer/pull"
	"github.com/pkg/errors"
	"github.com/rs/zerolog"
)

const stackedPullRequestMessage = "Merging stacked PRs via this endpoint is not supported"

const (
	asyncMergeStatusPending = "pending"
	asyncMergeStatusMerged  = "merged"
	asyncMergeStatusFailed  = "failed"
)

var (
	asyncMergePollInterval = 2 * time.Second
	asyncMergePollTimeout  = 60 * time.Second
)

type nonRetryableMergeError struct {
	msg string
}

func (e *nonRetryableMergeError) Error() string {
	return e.msg
}

type asyncMergeRequest struct {
	CommitTitle   string `json:"commit_title,omitempty"`
	CommitMessage string `json:"commit_message,omitempty"`
	SHA           string `json:"sha"`
	MergeMethod   string `json:"merge_method"`
	MergeAction   string `json:"merge_action"`
}

type asyncMergeResult struct {
	Status  string `json:"status"`
	Details struct {
		Message string `json:"message"`
		UUID    string `json:"uuid"`
		SHA     string `json:"sha"`
	} `json:"details"`
}

func isStackedPullRequestRejection(err error) bool {
	gerr, ok := errors.Cause(err).(*github.ErrorResponse)
	return ok &&
		gerr.Response != nil &&
		gerr.Response.StatusCode == http.StatusForbidden &&
		strings.Contains(gerr.Message, stackedPullRequestMessage)
}

// asyncMerge merges a stacked pull request through the async merge endpoint.
//
// For a stacked pull request GitHub also merges every open pull request below
// it in the stack, and Bulldozer has not evaluated those. The fallback is
// therefore limited to pull requests that target the repository's default
// branch: in a stack, only the bottom open pull request does.
func (m *GitHubMerger) asyncMerge(ctx context.Context, pullCtx pull.Context, method MergeMethod, msg CommitMessage) (string, error) {
	logger := zerolog.Ctx(ctx)

	repo, _, err := m.client.Repositories.Get(ctx, pullCtx.Owner(), pullCtx.Repo())
	if err != nil {
		return "", errors.Wrap(err, "could not get repository default branch")
	}
	base, _ := pullCtx.Branches()
	if base != repo.GetDefaultBranch() {
		return "", &nonRetryableMergeError{msg: fmt.Sprintf(
			"stacked pull request targets %q, not the default branch %q; merging it would also merge unevaluated pull requests below it",
			base, repo.GetDefaultBranch())}
	}

	logger.Info().Msg("Pull request is stacked, merging through the async merge endpoint")

	path := fmt.Sprintf("repos/%s/%s/pulls/%d/merge-async", pullCtx.Owner(), pullCtx.Repo(), pullCtx.Number())
	req, err := m.client.NewRequest(ctx, http.MethodPut, path, asyncMergeRequest{
		CommitTitle:   msg.Title,
		CommitMessage: msg.Message,
		SHA:           pullCtx.HeadSHA(),
		MergeMethod:   string(method),
		MergeAction:   "direct_merge",
	})
	if err != nil {
		return "", errors.WithStack(err)
	}

	result, err := m.doAsyncMerge(req)
	if err != nil {
		return "", err
	}

	deadline := time.Now().Add(asyncMergePollTimeout)
	for result.Status == asyncMergeStatusPending {
		if result.Details.UUID == "" {
			return "", errors.New("async merge is pending but GitHub returned no request id")
		}
		if time.Now().After(deadline) {
			return "", errors.Errorf("async merge %s still pending after %s", result.Details.UUID, asyncMergePollTimeout)
		}
		select {
		case <-ctx.Done():
			return "", errors.WithStack(ctx.Err())
		case <-time.After(asyncMergePollInterval):
		}

		req, err := m.client.NewRequest(ctx, http.MethodGet, path+"/"+result.Details.UUID, nil)
		if err != nil {
			return "", errors.WithStack(err)
		}
		if result, err = m.doAsyncMerge(req); err != nil {
			return "", err
		}
	}

	switch result.Status {
	case asyncMergeStatusMerged:
		return result.Details.SHA, nil
	case asyncMergeStatusFailed:
		return "", &nonRetryableMergeError{msg: fmt.Sprintf("async merge failed: %s", result.Details.Message)}
	default:
		return "", &nonRetryableMergeError{msg: fmt.Sprintf("async merge ended with unexpected status %q: %s", result.Status, result.Details.Message)}
	}
}

func (m *GitHubMerger) doAsyncMerge(req *http.Request) (*asyncMergeResult, error) {
	var accepted *github.AcceptedError
	var gerr *github.ErrorResponse
	resp, err := m.client.BareDo(req)
	switch {
	case err == nil:
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		return decodeAsyncMergeResult(body)
	case errors.As(err, &accepted):
		return decodeAsyncMergeResult(accepted.Raw)
	case errors.As(err, &gerr) && gerr.Response != nil && gerr.Response.StatusCode == http.StatusConflict:
		return pendingAsyncMergeFromConflict(gerr)
	default:
		return nil, errors.WithStack(err)
	}
}

func decodeAsyncMergeResult(body []byte) (*asyncMergeResult, error) {
	var result asyncMergeResult
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, errors.Wrap(err, "could not decode async merge response")
	}
	if result.Status == "" {
		return nil, errors.Errorf("async merge response has no status: %s", body)
	}
	return &result, nil
}

func pendingAsyncMergeFromConflict(gerr *github.ErrorResponse) (*asyncMergeResult, error) {
	body, err := io.ReadAll(gerr.Response.Body)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	var result asyncMergeResult
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, errors.Wrapf(gerr, "could not decode async merge conflict body: %v", err)
	}
	if result.Details.UUID == "" {
		return nil, errors.WithStack(gerr)
	}
	result.Status = asyncMergeStatusPending
	return &result, nil
}
