// Copyright 2023 Harness, Inc.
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

package merge

import (
	"time"

	pullreqevents "github.com/harness/gitness/app/events/pullreq"
	"github.com/harness/gitness/app/services/checkreq"
	"github.com/harness/gitness/app/services/codeowners"
	"github.com/harness/gitness/app/services/instrument"
	"github.com/harness/gitness/app/services/refcache"
	"github.com/harness/gitness/app/services/usergroup"
	"github.com/harness/gitness/app/sse"
	"github.com/harness/gitness/app/store"
	"github.com/harness/gitness/app/url"
	"github.com/harness/gitness/git"
	"github.com/harness/gitness/store/database/dbtx"
)

// Timeout is the max time we give a merge to succeed.
const Timeout = 3 * time.Minute

type Service struct {
	git               git.Interface
	tx                dbtx.Transactor
	eventReporter     *pullreqevents.Reporter
	repoFinder        refcache.RepoFinder
	repoStore         store.RepoStore
	pullreqStore      store.PullReqStore
	activityStore     store.PullReqActivityStore
	checkStore        store.CheckStore
	reviewerStore     store.PullReqReviewerStore
	suggestionStore   store.PullReqReviewerSuggestionStore
	autoMergeStore    store.AutoMergeStore
	codeOwners        *codeowners.Service
	userGroupService  usergroup.Service
	urlProvider       url.Provider
	sseStreamer       sse.Streamer
	instrumentation   instrument.Service
	checkRequirements checkreq.Provider
}

func NewService(
	git git.Interface,
	tx dbtx.Transactor,
	eventReporter *pullreqevents.Reporter,
	repoFinder refcache.RepoFinder,
	repoStore store.RepoStore,
	pullreqStore store.PullReqStore,
	activityStore store.PullReqActivityStore,
	checkStore store.CheckStore,
	reviewerStore store.PullReqReviewerStore,
	suggestionStore store.PullReqReviewerSuggestionStore,
	autoMergeStore store.AutoMergeStore,
	codeOwners *codeowners.Service,
	userGroupService usergroup.Service,
	urlProvider url.Provider,
	sseStreamer sse.Streamer,
	instrumentation instrument.Service,
	checkRequirements checkreq.Provider,
) *Service {
	return &Service{
		git:               git,
		tx:                tx,
		eventReporter:     eventReporter,
		repoFinder:        repoFinder,
		repoStore:         repoStore,
		pullreqStore:      pullreqStore,
		activityStore:     activityStore,
		checkStore:        checkStore,
		reviewerStore:     reviewerStore,
		suggestionStore:   suggestionStore,
		autoMergeStore:    autoMergeStore,
		codeOwners:        codeOwners,
		userGroupService:  userGroupService,
		urlProvider:       urlProvider,
		sseStreamer:       sseStreamer,
		instrumentation:   instrumentation,
		checkRequirements: checkRequirements,
	}
}
