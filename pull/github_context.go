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

package pull

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/go-github/v93/github"
	"github.com/palantir/go-baseapp/baseapp"
	"github.com/pkg/errors"
	"github.com/rcrowley/go-metrics"
	"github.com/rs/zerolog"
)

const (
	requiredStatusesSourceRulesetsKey            = "pull.required_statuses.source.rulesets"
	requiredStatusesSourceBranchProtectionKey    = "pull.required_statuses.source.branch_protection"
	requiredStatusesSourceNoneKey                = "pull.required_statuses.source.none"
	requiredStatusesTotalRulesetsKey             = "pull.required_statuses.total.rulesets"
	requiredStatusesTotalBranchProtectionKey     = "pull.required_statuses.total.branch_protection"
	requiredStatusesRulesetsFallbackEmptyKey     = "pull.required_statuses.rulesets_fallback.empty"
	requiredStatusesRulesetsFallbackNotFoundKey  = "pull.required_statuses.rulesets_fallback.not_found"
	requiredStatusesRulesetsFallbackForbiddenKey = "pull.required_statuses.rulesets_fallback.forbidden"
	requiredStatusesRulesetsErrorKey             = "pull.required_statuses.rulesets.errors"
)

// GithubContext is a Context implementation that gets information from GitHub.
// A new instance must be created for each request.
type GithubContext struct {
	client *github.Client

	owner  string
	repo   string
	number int
	pr     *github.PullRequest

	// cached fields
	comments               []string
	commits                []*Commit
	branchProtection       *github.Protection
	branchRules            *github.BranchRules
	rulesetsFallbackMetric string
	successStatuses        []string
	latestCheckRuns        []CheckRun
	changedFiles           []string
}

func NewGithubContext(client *github.Client, pr *github.PullRequest) Context {
	return &GithubContext{
		client: client,

		pr:     pr,
		owner:  pr.GetBase().GetRepo().GetOwner().GetLogin(),
		repo:   pr.GetBase().GetRepo().GetName(),
		number: pr.GetNumber(),
	}
}

func (ghc *GithubContext) Owner() string {
	return ghc.owner
}

func (ghc *GithubContext) Repo() string {
	return ghc.repo
}

func (ghc *GithubContext) Number() int {
	return ghc.number
}

func (ghc *GithubContext) Author() string {
	return ghc.pr.GetUser().GetLogin()
}

func (ghc *GithubContext) Locator() string {
	return fmt.Sprintf("%s/%s#%d", ghc.owner, ghc.repo, ghc.number)
}

func (ghc *GithubContext) Title() string {
	return ghc.pr.GetTitle()
}

func (ghc *GithubContext) Body() string {
	return ghc.pr.GetBody()
}

func (ghc *GithubContext) HeadSHA() string {
	return ghc.pr.GetHead().GetSHA()
}

func (ghc *GithubContext) MergeState(ctx context.Context) (*MergeState, error) {
	pr, _, err := ghc.client.PullRequests.Get(ctx, ghc.owner, ghc.repo, ghc.number)
	if err != nil {
		return nil, errors.Wrap(err, "failed to get pull request merge state")
	}

	return &MergeState{
		Closed:    pr.GetState() == "closed",
		Mergeable: pr.Mergeable,
	}, nil
}

func (ghc *GithubContext) Comments(ctx context.Context) ([]string, error) {
	if ghc.comments == nil {
		allComments := []string{}

		prCommentOpts := &github.PullRequestListCommentsOptions{PerPage: 100}
		for {
			comments, res, err := ghc.client.PullRequests.ListComments(ctx, ghc.owner, ghc.repo, ghc.number, prCommentOpts)
			if err != nil {
				return nil, errors.Wrap(err, "failed to list pull request comments")
			}

			for _, c := range comments {
				allComments = append(allComments, c.GetBody())
			}

			if res.NextPage == 0 {
				break
			}
			prCommentOpts.Page = res.NextPage
		}

		issueCommentOpts := &github.IssueListCommentsOptions{PerPage: 100}
		for {
			comments, res, err := ghc.client.Issues.ListComments(ctx, ghc.owner, ghc.repo, ghc.number, issueCommentOpts)
			if err != nil {
				return nil, errors.Wrap(err, "failed to list issue comments")
			}

			for _, c := range comments {
				allComments = append(allComments, c.GetBody())
			}

			if res.NextPage == 0 {
				break
			}
			issueCommentOpts.Page = res.NextPage
		}

		ghc.comments = allComments
	}

	return ghc.comments, nil
}

func (ghc *GithubContext) Commits(ctx context.Context) ([]*Commit, error) {
	if ghc.commits == nil {
		opts := &github.ListOptions{
			PerPage: 100,
		}

		var allCommits []*github.RepositoryCommit
		for {
			commits, resp, err := ghc.client.PullRequests.ListCommits(ctx, ghc.owner, ghc.repo, ghc.number, opts)
			if err != nil {
				return nil, errors.Wrap(err, "failed to list pull request commits")
			}
			allCommits = append(allCommits, commits...)
			if resp.NextPage == 0 {
				break
			}

			opts.Page = resp.NextPage
		}

		ghc.commits = make([]*Commit, len(allCommits))
		for i, c := range allCommits {
			ghc.commits[i] = &Commit{
				SHA:     c.GetCommit().GetSHA(),
				Message: c.GetCommit().GetMessage(),
			}
		}
	}
	return ghc.commits, nil
}

func (ghc *GithubContext) RequiredStatuses(ctx context.Context) ([]string, error) {
	logger := zerolog.Ctx(ctx)

	rulesetStatuses, err := ghc.requiredStatusesFromRulesets(ctx)
	if err != nil {
		return nil, err
	}
	if len(rulesetStatuses) > 0 {
		recordRequiredStatuses(ctx, requiredStatusesSourceRulesetsKey, requiredStatusesTotalRulesetsKey, len(rulesetStatuses))
		logger.Debug().Msgf("Using %d required status checks from rulesets for %s", len(rulesetStatuses), ghc.Locator())
		return rulesetStatuses, nil
	}

	fallbackMetric := ghc.rulesetsFallbackMetric
	if fallbackMetric == "" {
		fallbackMetric = requiredStatusesRulesetsFallbackEmptyKey
	}
	incrementCounter(ctx, fallbackMetric, 1)
	logger.Debug().Msgf("No ruleset status checks found for %s, falling back to classic branch protection", ghc.Locator())

	if ghc.branchProtection == nil {
		if err := ghc.loadBranchProtection(ctx); err != nil {
			return nil, err
		}
	}

	branchProtectionStatuses := requiredStatusesFromBranchProtection(ghc.branchProtection)
	if len(branchProtectionStatuses) > 0 {
		recordRequiredStatuses(ctx, requiredStatusesSourceBranchProtectionKey, requiredStatusesTotalBranchProtectionKey, len(branchProtectionStatuses))
		return branchProtectionStatuses, nil
	}

	incrementCounter(ctx, requiredStatusesSourceNoneKey, 1)
	return nil, nil
}

func (ghc *GithubContext) loadRulesForBranch(ctx context.Context) error {
	if ghc.branchRules != nil {
		return nil
	}

	rules, _, err := ghc.client.Repositories.ListRulesForBranch(ctx, ghc.owner, ghc.repo, ghc.pr.GetBase().GetRef(), nil)
	if err != nil {
		switch {
		case isNotFound(err):
			ghc.branchRules = &github.BranchRules{}
			ghc.rulesetsFallbackMetric = requiredStatusesRulesetsFallbackNotFoundKey
			return nil
		case isForbidden(err):
			zerolog.Ctx(ctx).Warn().Msgf("Cannot read rulesets due to insufficient permissions, falling back to classic branch protection for %s", ghc.Locator())
			ghc.branchRules = &github.BranchRules{}
			ghc.rulesetsFallbackMetric = requiredStatusesRulesetsFallbackForbiddenKey
			return nil
		default:
			incrementCounter(ctx, requiredStatusesRulesetsErrorKey, 1)
			return errors.Wrapf(err, "cannot get branch rules for %s", ghc.Locator())
		}
	}

	ghc.branchRules = rules
	ghc.rulesetsFallbackMetric = ""
	return nil
}

func (ghc *GithubContext) requiredStatusesFromRulesets(ctx context.Context) ([]string, error) {
	if err := ghc.loadRulesForBranch(ctx); err != nil {
		return nil, err
	}

	seen := make(map[string]struct{})
	var statuses []string
	for _, rule := range ghc.branchRules.RequiredStatusChecks {
		for _, check := range rule.Parameters.RequiredStatusChecks {
			appendUniqueStatus(seen, &statuses, check.Context)
		}
	}
	return statuses, nil
}

func (ghc *GithubContext) PushRestrictions(ctx context.Context) (bool, error) {
	if ghc.branchProtection == nil {
		if err := ghc.loadBranchProtection(ctx); err != nil {
			return false, err
		}
	}
	if r := ghc.branchProtection.GetRestrictions(); r != nil {
		return len(r.Users) > 0 || len(r.Teams) > 0, nil
	}
	return false, nil
}

func (ghc *GithubContext) loadBranchProtection(ctx context.Context) error {
	protection, _, err := ghc.client.Repositories.GetBranchProtection(ctx, ghc.owner, ghc.repo, ghc.pr.GetBase().GetRef())
	if err != nil {
		if isNotFound(err) || err == github.ErrBranchNotProtected {
			ghc.branchProtection = &github.Protection{}
			return nil
		}
		return errors.Wrapf(err, "cannot get branch protection for %s", ghc.Locator())
	}
	ghc.branchProtection = protection
	return nil
}

func isNotFound(err error) bool {
	rerr, ok := err.(*github.ErrorResponse)
	return ok && rerr.Response.StatusCode == http.StatusNotFound
}

func isForbidden(err error) bool {
	rerr, ok := err.(*github.ErrorResponse)
	return ok && rerr.Response.StatusCode == http.StatusForbidden
}

func (ghc *GithubContext) CurrentSuccessStatuses(ctx context.Context) ([]string, error) {
	if ghc.successStatuses == nil {
		opts := &github.ListOptions{PerPage: 100}
		successStatuses := []string{}
		allowedCheckConclusions := map[string]bool{
			"success": true,
			"neutral": true,
			"skipped": true,
		}

		for {
			combinedStatus, res, err := ghc.client.Repositories.GetCombinedStatus(ctx, ghc.owner, ghc.repo, ghc.pr.GetHead().GetSHA(), opts)
			if err != nil {
				return ghc.successStatuses, errors.Wrapf(err, "cannot get combined status for SHA %s on %s", ghc.pr.GetHead().GetSHA(), ghc.Locator())
			}

			for _, s := range combinedStatus.Statuses {
				if s.GetState() == "success" {
					successStatuses = append(successStatuses, s.GetContext())
				}
			}

			if res.NextPage == 0 {
				break
			}
			opts.Page = res.NextPage
		}

		checkOpts := &github.ListCheckRunsOptions{PerPage: 100}
		for {
			checkRuns, res, err := ghc.client.Checks.ListCheckRunsForRef(ctx, ghc.owner, ghc.repo, ghc.pr.GetHead().GetSHA(), checkOpts)
			if err != nil {
				return ghc.successStatuses, errors.Wrapf(err, "cannot get check runs for SHA %s on %s", ghc.pr.GetHead().GetSHA(), ghc.Locator())
			}

			for _, s := range checkRuns.CheckRuns {
				if allowedCheckConclusions[s.GetConclusion()] {
					successStatuses = append(successStatuses, s.GetName())
				}
			}

			if res.NextPage == 0 {
				break
			}
			checkOpts.Page = res.NextPage
		}

		ghc.successStatuses = successStatuses
	}

	return ghc.successStatuses, nil
}

func (ghc *GithubContext) LatestCheckRuns(ctx context.Context) ([]CheckRun, error) {
	if ghc.latestCheckRuns != nil {
		return ghc.latestCheckRuns, nil
	}

	latestCheckRuns := []CheckRun{}

	checkOpts := &github.ListCheckRunsOptions{
		Filter:      github.Ptr("latest"),
		ListOptions: github.ListOptions{PerPage: 100},
	}
	for {
		checkRuns, res, err := ghc.client.Checks.ListCheckRunsForRef(ctx, ghc.owner, ghc.repo, ghc.pr.GetHead().GetSHA(), checkOpts)
		if err != nil {
			return nil, errors.Wrapf(err, "cannot get latest check runs for SHA %s on %s", ghc.pr.GetHead().GetSHA(), ghc.Locator())
		}

		for _, run := range checkRuns.CheckRuns {
			latestCheckRuns = append(latestCheckRuns, CheckRun{
				Name:        run.GetName(),
				AppSlug:     run.GetApp().GetSlug(),
				Conclusion:  run.GetConclusion(),
				OutputTitle: run.GetOutput().GetTitle(),
			})
		}

		if res.NextPage == 0 {
			break
		}
		checkOpts.Page = res.NextPage
	}

	ghc.latestCheckRuns = latestCheckRuns

	return ghc.latestCheckRuns, nil
}

func (ghc *GithubContext) ChangedFiles(ctx context.Context) ([]string, error) {
	if ghc.changedFiles != nil {
		return ghc.changedFiles, nil
	}

	changedFiles := []string{}
	filesRead := 0

	opts := &github.ListOptions{PerPage: 100}
	for {
		files, res, err := ghc.client.PullRequests.ListFiles(ctx, ghc.owner, ghc.repo, ghc.number, opts)
		if err != nil {
			return nil, errors.Wrapf(err, "cannot list changed files on %s", ghc.Locator())
		}

		for _, file := range files {
			filesRead++
			changedFiles = append(changedFiles, file.GetFilename())
			if file.GetPreviousFilename() != "" {
				changedFiles = append(changedFiles, file.GetPreviousFilename())
			}
		}

		if res.NextPage == 0 {
			break
		}
		opts.Page = res.NextPage
	}

	expected, err := ghc.changedFileCount(ctx)
	if err != nil {
		return nil, err
	}
	if expected > filesRead {
		return nil, errors.Errorf("read %d of %d changed files on %s", filesRead, expected, ghc.Locator())
	}

	ghc.changedFiles = changedFiles

	return ghc.changedFiles, nil
}

func (ghc *GithubContext) changedFileCount(ctx context.Context) (int, error) {
	if ghc.pr.ChangedFiles != nil {
		return ghc.pr.GetChangedFiles(), nil
	}

	pr, _, err := ghc.client.PullRequests.Get(ctx, ghc.owner, ghc.repo, ghc.number)
	if err != nil {
		return 0, errors.Wrapf(err, "cannot get the changed file count on %s", ghc.Locator())
	}
	return pr.GetChangedFiles(), nil
}

func (ghc *GithubContext) BaseBranchFile(ctx context.Context, path string) ([]byte, bool, error) {
	baseRef := ghc.pr.GetBase().GetRef()
	fileContent, _, _, err := ghc.client.Repositories.GetContents(ctx, ghc.owner, ghc.repo, path, &github.RepositoryContentGetOptions{Ref: baseRef})
	if err != nil {
		if isNotFound(err) {
			return nil, false, nil
		}
		return nil, false, errors.Wrapf(err, "cannot get %s on branch %s of %s", path, baseRef, ghc.Locator())
	}
	if fileContent == nil {
		return nil, false, errors.Errorf("%s on branch %s of %s is not a file", path, baseRef, ghc.Locator())
	}

	content, err := fileContent.GetContent()
	if err != nil {
		return nil, false, errors.Wrapf(err, "cannot decode %s on branch %s of %s", path, baseRef, ghc.Locator())
	}
	return []byte(content), true, nil
}

func requiredStatusesFromBranchProtection(protection *github.Protection) []string {
	if protection == nil {
		return nil
	}

	checks := protection.GetRequiredStatusChecks()
	if checks == nil {
		return nil
	}

	seen := make(map[string]struct{})
	var statuses []string
	if checks.Contexts != nil {
		for _, context := range *checks.Contexts {
			appendUniqueStatus(seen, &statuses, context)
		}
	}
	if checks.Checks != nil {
		for _, check := range *checks.Checks {
			appendUniqueStatus(seen, &statuses, check.Context)
		}
	}
	return statuses
}

func appendUniqueStatus(seen map[string]struct{}, statuses *[]string, status string) {
	if status == "" {
		return
	}
	if _, ok := seen[status]; ok {
		return
	}
	seen[status] = struct{}{}
	*statuses = append(*statuses, status)
}

func recordRequiredStatuses(ctx context.Context, sourceMetric, totalMetric string, count int) {
	incrementCounter(ctx, sourceMetric, 1)
	incrementCounter(ctx, totalMetric, int64(count))
}

func incrementCounter(ctx context.Context, key string, delta int64) {
	metrics.GetOrRegisterCounter(key, baseapp.MetricsCtx(ctx)).Inc(delta)
}

func (ghc *GithubContext) Branches() (base string, head string) {
	base = ghc.pr.GetBase().GetRef()

	// if the repository is a fork, use label to include the owner prefix
	if ghc.pr.GetHead().GetRepo().GetID() == ghc.pr.GetBase().GetRepo().GetID() {
		head = ghc.pr.GetHead().GetRef()
	} else {
		head = ghc.pr.GetHead().GetLabel()
	}

	return
}

func (ghc *GithubContext) Labels(ctx context.Context) ([]string, error) {
	var labelNames []string
	for _, label := range ghc.pr.Labels {
		labelNames = append(labelNames, label.GetName())
	}
	return labelNames, nil
}

func (ghc *GithubContext) IsTargeted(ctx context.Context) (bool, error) {
	ref := fmt.Sprintf("refs/heads/%s", ghc.pr.GetHead().GetRef())

	prs, err := GetAllOpenPullRequestsForRef(ctx, ghc.client.PullRequests, ghc.owner, ghc.repo, ref)
	if err != nil {
		return false, errors.Wrap(err, "failed to determine targeted status")
	}
	return len(prs) > 0, nil
}

func (ghc *GithubContext) IsDraft(ctx context.Context) bool {
	return ghc.pr.GetDraft()
}

func (ghc *GithubContext) AutoMerge(ctx context.Context) bool {
	autoMerge := ghc.pr.GetAutoMerge()

	return autoMerge != nil
}

// type assertion
var _ Context = &GithubContext{}
