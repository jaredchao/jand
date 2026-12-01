# Deploy a Jand relay

Use the Linux archive matching your server's CPU. The same executable provides the client and the relay. Run these checks from the unzipped deployment kit:

```sh
uname -m
sha256sum --check SHA256SUMS.txt
```

For x86_64, extract `jand-__VERSION__-linux-amd64.tar.gz`. For aarch64, extract `jand-__VERSION__-linux-arm64.tar.gz`. Check `./jand --version` in the extracted directory before installing the binary. The following commands assume a new deployment with Supervisor and Nginx; adapt the paths to your host.

## Start the relay

Install the executable at `/usr/local/bin/jand`. Create a dedicated, unprivileged `jand` service account using your operating system's account tools. Check the include directory configured in supervisord.conf and the location of the log file in `jand-relay.supervisor.conf`. Install that sample in the Supervisor include directory, with the correct extension. It listens on `127.0.0.1:8787`. Check the port is free before starting. Set `autostart=true` in the installed configuration when the relay should start with Supervisor.

```sh
sudo supervisorctl reread
sudo supervisorctl update jand-relay
sudo supervisorctl status jand-relay
```

The example uses `autostart=false`. If the new program is stopped, run `sudo supervisorctl start jand-relay`. Check the local service:

```sh
curl -fsS http://127.0.0.1:8787/healthz
```

Confirm the version and chat features. The relay stores pending encrypted files and rooms in memory. An upgrade or restart discards live rooms and unclaimed files. Schedule upgrades after active sessions finish and keep the previous binary and configuration for rollback.

To change capacity, timeouts, or access policy, edit a copy of `relay.json.example` and add `--config /etc/jand/relay.json` to the service command. Check the effective configuration before restarting:

```sh
jand relay --config /etc/jand/relay.json --print-config
```

Public relays accept new handoffs and invitations without a token. Their health endpoint reports `"access":false`. A private relay can require a token for creation by configuring SHA-256 token hashes under `access.tokens_sha256`. Senders configure `JAND_ACCESS_TOKEN` or `access_token_file`. Exchange tokens privately.

## Enable HTTPS

Point the chosen DNS name to your host and obtain a certificate. Incorporate `nginx.conf.example` or `Caddyfile.example` into the existing configuration with your real domain and certificate paths. Leave the relay on loopback and use HTTPS on the public endpoint. Disable proxy request/response buffering and avoid access logs that record room paths. With Nginx, verify the configuration with `nginx -t` before reloading.

From another machine, check `https://<your-domain>/healthz`. Then send a disposable file, claim it using its full link, and verify the receipt. Invite a second client to a chat, exchange messages, and close the room. In the source checkout, `scripts/remote_smoke.py --relay https://<your-domain>` and `scripts/chat_smoke.py https://<your-domain>` exercise these workflows with the local client built by `make build`.

The International client defaults to `__RELAY_URL__`. Use `jand setup --relay https://<your-domain>` to configure a different service.
