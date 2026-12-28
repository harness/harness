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
	"testing"

	"github.com/harness/gitness/app/services/protection"
	"github.com/harness/gitness/types"
	"github.com/harness/gitness/types/enum"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeBranchRules answers the code owners mode of the matching rules.
type fakeBranchRules struct {
	protection.BranchProtection
	mode enum.CodeOwnersMode
	// noRule means that no rule matches the branch. By default a rule does.
	noRule bool
	err    error
}

func (f fakeBranchRules) HasCodeOwnersModeRule(protection.CodeOwnersModeInput) (bool, error) {
	return !f.noRule, f.err
}

func (f fakeBranchRules) GetCodeOwnersMode(protection.CodeOwnersModeInput) (enum.CodeOwnersMode, error) {
	return f.mode, f.err
}

type fakeRuleLoader struct {
	rules fakeBranchRules
	err   error
}

func (f fakeRuleLoader) ListRepoBranchRules(context.Context, int64) (protection.BranchProtection, error) {
	return f.rules, f.err
}

func TestConfigCodeOwnerSettings(t *testing.T) {
	tests := []struct {
		name        string
		enabled     bool
		ruleMode    enum.CodeOwnersMode
		noRule      bool
		wantEnabled bool
		wantMode    CodeOwnerMode
	}{
		{"disabled by default", false, enum.CodeOwnersModeAdaptive, false, false, CodeOwnerModeStrict},
		{"strict rules", true, enum.CodeOwnersModeStrict, false, true, CodeOwnerModeStrict},
		{"adaptive rules", true, enum.CodeOwnersModeAdaptive, false, true, CodeOwnerModeAdaptive},
		{"a rule that sets off opts out", true, enum.CodeOwnersModeOff, false, false, CodeOwnerModeStrict},
		{"no matching rule keeps the toggle in charge", true, enum.CodeOwnersModeOff, true, true, CodeOwnerModeStrict},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &types.Config{}
			cfg.PullReq.CodeOwnerReevalEnabled = tt.enabled
			// The server config no longer decides the mode.
			cfg.PullReq.CodeOwnerReevalMode = "strict"
			p := &configCodeOwnerSettings{
				config:  cfg,
				rules:   fakeRuleLoader{rules: fakeBranchRules{mode: tt.ruleMode, noRule: tt.noRule}},
				actorID: func() (int64, error) { return 77, nil },
			}

			got, err := p.CodeOwnerSettings(t.Context(), &types.RepositoryCore{}, &types.PullReq{})

			require.NoError(t, err)
			assert.Equal(t, tt.wantEnabled, got.Enabled)
			assert.Equal(t, tt.wantMode, got.Mode)
			if tt.wantEnabled {
				assert.Equal(t, int64(77), got.ActorID)
			}
		})
	}
}

func TestConfigCodeOwnerSettings_RuleErrorsAreErrors(t *testing.T) {
	cfg := &types.Config{}
	cfg.PullReq.CodeOwnerReevalEnabled = true
	actor := func() (int64, error) { return 77, nil }

	t.Run("loading the rules fails", func(t *testing.T) {
		p := &configCodeOwnerSettings{config: cfg, actorID: actor,
			rules: fakeRuleLoader{err: errors.New("db down")}}
		_, err := p.CodeOwnerSettings(t.Context(), &types.RepositoryCore{}, &types.PullReq{})
		require.Error(t, err)
	})

	t.Run("evaluating the rules fails", func(t *testing.T) {
		p := &configCodeOwnerSettings{config: cfg, actorID: actor,
			rules: fakeRuleLoader{rules: fakeBranchRules{err: errors.New("bad rule")}}}
		_, err := p.CodeOwnerSettings(t.Context(), &types.RepositoryCore{}, &types.PullReq{})
		require.Error(t, err)
	})
}

func TestConfigCodeOwnerSettings_DisabledDoesNotNeedAnActor(t *testing.T) {
	cfg := &types.Config{}
	p := &configCodeOwnerSettings{config: cfg, actorID: func() (int64, error) { panic("actor must not be resolved") }}

	got, err := p.CodeOwnerSettings(t.Context(), &types.RepositoryCore{}, &types.PullReq{})

	require.NoError(t, err)
	assert.False(t, got.Enabled)
}

// The system service principal is only set up after the event readers are launched, so an early
// push must not panic the handler.
func TestConfigCodeOwnerSettings_UnavailableActorIsAnError(t *testing.T) {
	config := &types.Config{}
	config.PullReq.CodeOwnerReevalEnabled = true
	provider := &configCodeOwnerSettings{
		config:  config,
		rules:   fakeRuleLoader{rules: fakeBranchRules{mode: enum.CodeOwnersModeStrict}},
		actorID: func() (int64, error) { return 0, errors.New("system service principal is not available yet") },
	}

	_, err := provider.CodeOwnerSettings(context.Background(), &types.RepositoryCore{}, &types.PullReq{})

	require.Error(t, err)
}

func TestNewConfigCodeOwnerSettings(t *testing.T) {
	config := &types.Config{}
	loader := fakeRuleLoader{rules: fakeBranchRules{mode: enum.CodeOwnersModeAdaptive}}
	provider, ok := NewConfigCodeOwnerSettings(config, loader).(*configCodeOwnerSettings)

	require.True(t, ok)
	require.Same(t, config, provider.config)
	require.Equal(t, loader, provider.rules)
	require.NotNil(t, provider.actorID)

	// Whether the system service principal is set up depends on the process, so only the contract is checked:
	// an actor is either returned with an ID or not at all.
	id, err := provider.actorID()
	if err == nil {
		require.NotZero(t, id)
	} else {
		require.Zero(t, id)
	}
}
