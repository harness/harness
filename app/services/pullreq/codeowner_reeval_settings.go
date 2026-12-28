// Copyright 2026 Harness, Inc.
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

package pullreq

import (
	"context"
	"errors"
	"fmt"

	"github.com/harness/gitness/app/bootstrap"
	"github.com/harness/gitness/app/services/protection"
	"github.com/harness/gitness/types"
	"github.com/harness/gitness/types/enum"
)

// BranchRuleLoader loads the branch rules of a repository. It is satisfied by protection.Manager.
type BranchRuleLoader interface {
	ListRepoBranchRules(ctx context.Context, repoID int64) (protection.BranchProtection, error)
}

// configCodeOwnerSettings reads the reviewer recommendations toggle from the server config and the code owners
// mode from the branch rules of the pull request. The mode of the rules is the setting: the strictest rule that matches
// its target branch decides, so the pull request is handled adaptively only if no matching rule is strict.
type configCodeOwnerSettings struct {
	config  *types.Config
	rules   BranchRuleLoader
	actorID func() (int64, error)
}

// NewConfigCodeOwnerSettings returns the settings provider backed by the server config and the branch rules.
// The recommendations are recorded as the system service principal.
func NewConfigCodeOwnerSettings(config *types.Config, rules BranchRuleLoader) CodeOwnerSettingsProvider {
	return &configCodeOwnerSettings{
		config:  config,
		rules:   rules,
		actorID: systemServiceActorID,
	}
}

// systemServiceActorID returns the principal the recommendations are recorded as. The system service is set
// up after the event readers are launched, so a push that arrives in between has no actor yet.
func systemServiceActorID() (int64, error) {
	principal, ok := bootstrap.SystemServicePrincipal()
	if !ok {
		return 0, errors.New("system service principal is not set up yet")
	}
	return principal.ID, nil
}

func (p *configCodeOwnerSettings) CodeOwnerSettings(
	ctx context.Context, repo *types.RepositoryCore, pr *types.PullReq,
) (CodeOwnerRecommendationSettings, error) {
	if !p.config.PullReq.CodeOwnerReevalEnabled {
		// Without recommendations there are no decisions, so adaptive rules behave like strict ones.
		return CodeOwnerRecommendationSettings{Mode: CodeOwnerModeStrict}, nil
	}

	ruleMode, hasRule, err := p.ruleMode(ctx, repo, pr)
	if err != nil {
		return CodeOwnerRecommendationSettings{}, err
	}
	if hasRule && ruleMode == enum.CodeOwnersModeOff {
		// A matching rule opted out of code owner handling. Without any matching rule the toggle decides alone.
		return CodeOwnerRecommendationSettings{Mode: CodeOwnerModeStrict}, nil
	}
	mode := CodeOwnerModeStrict
	if ruleMode == enum.CodeOwnersModeAdaptive {
		mode = CodeOwnerModeAdaptive
	}

	actorID, err := p.actorID()
	if err != nil {
		return CodeOwnerRecommendationSettings{}, err
	}

	return CodeOwnerRecommendationSettings{Enabled: true, Mode: mode, ActorID: actorID}, nil
}

// ruleMode returns the code owners mode of the rules matching the target branch of the pull request and whether
// any rule matches at all.
func (p *configCodeOwnerSettings) ruleMode(
	ctx context.Context, repo *types.RepositoryCore, pr *types.PullReq,
) (enum.CodeOwnersMode, bool, error) {
	rules, err := p.rules.ListRepoBranchRules(ctx, repo.ID)
	if err != nil {
		return enum.CodeOwnersModeOff, false, fmt.Errorf("failed to list branch rules: %w", err)
	}

	in := protection.CodeOwnersModeInput{Repo: repo, TargetBranch: pr.TargetBranch}

	hasRule, err := rules.HasCodeOwnersModeRule(in)
	if err != nil {
		return enum.CodeOwnersModeOff, false, fmt.Errorf("failed to check the branch rules for a match: %w", err)
	}

	mode, err := rules.GetCodeOwnersMode(in)
	if err != nil {
		return enum.CodeOwnersModeOff, false, fmt.Errorf("failed to get code owners mode of the branch rules: %w", err)
	}

	return mode, hasRule, nil
}
