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
	"errors"
	"testing"

	"github.com/google/go-github/v84/github"
	"github.com/palantir/go-githubapp/githubapp"
	"github.com/shurcooL/githubv4"
	"github.com/stretchr/testify/require"
)

type countingClientCreator struct {
	githubapp.ClientCreator
	installationClients int
}

func (c *countingClientCreator) NewInstallationClient(installationID int64) (*github.Client, error) {
	c.installationClients++
	return nil, errors.New("stop after counting")
}

func (c *countingClientCreator) NewInstallationV4Client(installationID int64) (*githubv4.Client, error) {
	return nil, errors.New("unused")
}

func TestPullRequestReviewThreadHandlesThreadEvent(t *testing.T) {
	h := &PullRequestReviewThread{}
	require.Equal(t, []string{"pull_request_review_thread"}, h.Handles())
}

func TestPullRequestReviewThreadEvaluatesOnlyWhenResolved(t *testing.T) {
	payload := func(action string) []byte {
		return []byte(`{"action":"` + action + `","pull_request":{"number":7},"repository":{"name":"repo","owner":{"login":"owner"}},"installation":{"id":1}}`)
	}

	creator := &countingClientCreator{}
	h := &PullRequestReviewThread{Base: Base{ClientCreator: creator}}

	require.NoError(t, h.Handle(context.Background(), "pull_request_review_thread", "d1", payload("unresolved")))
	require.Equal(t, 0, creator.installationClients)

	require.Error(t, h.Handle(context.Background(), "pull_request_review_thread", "d2", payload("resolved")))
	require.Equal(t, 1, creator.installationClients)
}
