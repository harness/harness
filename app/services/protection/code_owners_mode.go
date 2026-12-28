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

package protection

import (
	"encoding/json"

	"github.com/harness/gitness/types/enum"
)

// PreserveCodeOwnersMode keeps the code owners mode of a stored branch rule definition when an update doesn't
// mention it. Clients that predate the mode only know the request_code_owners switch: reading a rule, editing it
// and writing it back would turn an adaptive rule into a strict one. The stored mode is kept only if it agrees
// with the switch the client sent, so a client that deliberately changes the switch still changes the rule.
// The new definition is returned as is whenever it can't be interpreted, validation reports those cases.
func PreserveCodeOwnersMode(oldDef, newDef json.RawMessage) json.RawMessage {
	oldReviewers, _, ok := reviewersOf(oldDef)
	if !ok {
		return newDef
	}
	var oldMode enum.CodeOwnersMode
	if raw, found := oldReviewers["code_owners_mode"]; !found || json.Unmarshal(raw, &oldMode) != nil {
		return newDef
	}
	// Only adaptive can't be derived from the switch. Strict and off are what an absent mode resolves to.
	if oldMode != enum.CodeOwnersModeAdaptive {
		return newDef
	}

	newReviewers, newPullReq, ok := reviewersOf(newDef)
	if !ok {
		return newDef
	}
	if _, found := newReviewers["code_owners_mode"]; found {
		return newDef
	}
	var requested bool
	if raw, found := newReviewers["request_code_owners"]; found && json.Unmarshal(raw, &requested) != nil {
		return newDef
	}
	if !requested {
		return newDef
	}

	modeJSON, err := json.Marshal(oldMode)
	if err != nil {
		return newDef
	}
	newReviewers["code_owners_mode"] = modeJSON
	return rebuildDefinition(newDef, newPullReq, newReviewers)
}

// reviewersOf returns the pullreq.reviewers object of a definition and the pullreq object it is part of.
func reviewersOf(def json.RawMessage) (reviewers, pullReq map[string]json.RawMessage, ok bool) {
	var top map[string]json.RawMessage
	if json.Unmarshal(def, &top) != nil {
		return nil, nil, false
	}
	pullReq = map[string]json.RawMessage{}
	if raw, found := top["pullreq"]; found && json.Unmarshal(raw, &pullReq) != nil {
		return nil, nil, false
	}
	reviewers = map[string]json.RawMessage{}
	if raw, found := pullReq["reviewers"]; found && json.Unmarshal(raw, &reviewers) != nil {
		return nil, nil, false
	}
	return reviewers, pullReq, true
}

func rebuildDefinition(def json.RawMessage, pullReq, reviewers map[string]json.RawMessage) json.RawMessage {
	var top map[string]json.RawMessage
	if json.Unmarshal(def, &top) != nil {
		return def
	}
	rawReviewers, err := json.Marshal(reviewers)
	if err != nil {
		return def
	}
	pullReq["reviewers"] = rawReviewers
	rawPullReq, err := json.Marshal(pullReq)
	if err != nil {
		return def
	}
	top["pullreq"] = rawPullReq
	out, err := json.Marshal(top)
	if err != nil {
		return def
	}
	return out
}
