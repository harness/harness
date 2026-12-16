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

Use the configured public URL for the Drone UI, including when an installation
has additional hostnames. Dashboards on another origin must authenticate API
requests with an API token in the `Authorization` header. Drone session cookies
work for browser clients on the configured public origin.

If a proxy sets `Referrer-Policy: no-referrer`, preserve `Sec-Fetch-Site`.
Browsers that send `Origin: null` need to send `Sec-Fetch-Site: same-origin`
for cookie-authenticated writes.

## Repository configuration paths

Set the repository's configuration path to the actual path in the repository.
If `ci%20files/build.yml` was saved to refer to `ci files/build.yml`, change the
setting to `ci files/build.yml`. If the filename itself contains the characters
`%20`, leave the setting as it is. This applies to previously encoded settings
on GitHub, Gitee, Gitea, Gogs, Bitbucket Cloud and Bitbucket Server. GitLab path
handling is unchanged. Verify any updated path by running a build that uses it.
