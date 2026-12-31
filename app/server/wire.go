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

package server

import (
	nethttp "net/http"

	"github.com/harness/gitness/app/router"
	"github.com/harness/gitness/http"
	"github.com/harness/gitness/tracing"
	"github.com/harness/gitness/types"

	"github.com/google/wire"
)

// WireSet provides a wire set for this package.
var WireSet = wire.NewSet(ProvideServer)

// ProvideServer provides a server instance.
func ProvideServer(config *types.Config, router *router.Router) *Server {
	var handler nethttp.Handler = router
	if tracing.Enabled(config.Tracing.Exporter) && config.Tracing.HTTPGRPCEnabled {
		handler = tracing.HTTPHandler(router)
	}

	return &Server{
		http.NewServer(
			http.Config{
				Host:        config.HTTP.Host,
				Port:        config.HTTP.Port,
				Acme:        config.Acme.Enabled,
				AcmeHost:    config.Acme.Host,
				IdleTimeout: config.HTTP.IdleTimeout,
			},
			handler,
		),
	}
}
