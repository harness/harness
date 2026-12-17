# Upgrading Drone

## Browser access behind a reverse proxy

Set `DRONE_SERVER_PROTO` and `DRONE_SERVER_HOST` to the public URL that people
use to open Drone. For `https://ci.example.com:8443`, set
`DRONE_SERVER_PROTO=https` and `DRONE_SERVER_HOST=ci.example.com:8443`, even if
the proxy connects to Drone over HTTP. Use the host with its port when the
public port is non-default. Keep browser `Origin`, `Referer` and
`Sec-Fetch-Site` headers intact at the proxy.

After upgrading, sign in at the public URL and confirm that saving a repository
setting works. If the UI loads but writes return HTTP 403, check the configured
scheme, hostname and port against the public URL.

Browsers that send `Sec-Fetch-Site: same-origin` can write to the Drone API
from the UI on the same hostname, including an alias. Browsers without Fetch
Metadata need the configured public origin. Dashboards on a different origin
must authenticate with an API token. Prefer the `Authorization` header.

`Referrer-Policy: no-referrer` can make a browser send `Origin: null` on a
same-origin write. That request needs `Sec-Fetch-Site: same-origin` to use a
session cookie. When supporting browsers without Fetch Metadata, such as Safari
before 16.4, use `Referrer-Policy: same-origin` at Drone and at the proxy. This
keeps referrer information on the Drone origin.

## Repository configuration paths

On GitHub, Gitee, Gitea, Gogs, Bitbucket Cloud and Bitbucket Server, Drone keeps
the meaning of existing URL-encoded repository config paths. Both
`ci%20files/build.yml` and `ci files/build.yml` refer to a directory with a
space. An existing `./ci%20files/build.yml` also works. If the directory
actually contains the characters `%20`, use the saved path
`ci%2520files/build.yml`. GitLab uses the literal path. Use `/` for directory
separators and prefer paths without `.` or `..` segments.

In Jsonnet imports, use literal repository filenames and `/` between
directories. The entry file's imports resolve from the repository root, even
when the saved config path is in a subdirectory. Imports from libraries are
relative to the library. For a directory named `ci files`, prefer
`import 'ci files/lib.libsonnet'`. On the six hosts listed above, Drone tries
the literal path first and, if the file is missing, can decode legacy escapes
that leave directory separators and path segments intact. If an imported
filename contains a backslash, rename the file.

## Building from source

Use Go 1.26.12 or newer. Go's runtime can account for Linux container CPU limits
when choosing its default `GOMAXPROCS`. Set `GOMAXPROCS` explicitly if your
deployment needs a fixed value.
