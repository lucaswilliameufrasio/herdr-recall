#!/bin/sh
# Ensaio isolado: imagem, proxy HTTPS, setup com token, cookie Secure,
# backup com o processo parado e restauração noutra instância.
# Não publica imagem e não fala com uma VPS.
# Segredos ficam em arquivos 0600 e não aparecem no stdout nem na linha de comando.
set -eu

root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
port=${RECALL_PORT:-18788}
restore_port=${RECALL_RESTORE_PORT:-18789}
proxy_port=${RECALL_PROXY_PORT:-18443}
project=herdr-recall-rehearse
restore_project=herdr-recall-rehearse-restore
image=herdr-recall-rehearse:local
arch=${GOARCH:-amd64}
work=$(mktemp -d)
proxy_pid=
data=$work/data
restore_data=$work/restore
backup_empty=$work/backup-empty
backup_operator=$work/backup-operator

docker_cmd() {
	if [ -n "${DOCKER_CONTEXT:-}" ]; then
		docker --context "$DOCKER_CONTEXT" "$@"
	else
		docker "$@"
	fi
}

say() {
	printf '%s\n' "$1"
}

fail() {
	printf '%s\n' "$1" >&2
	exit 1
}

compose() {
	name=$1
	dir=$2
	pub=$3
	shift 3
	RECALL_IMAGE=$image RECALL_DATA_DIR=$dir RECALL_PORT=$pub \
		docker_cmd compose -p "$name" -f "$root/deploy/compose.yaml" "$@"
}

install_token() {
	dir=$1
	docker_cmd run --rm --user 0 --entrypoint sh \
		-v "$dir:/data" -v "$work/token:/token:ro" mariadb:10.11 \
		-c 'cp /token /data/setup-token && chown 65532:65532 /data/setup-token && chmod 0600 /data/setup-token' >/dev/null
}

cleanup() {
	if [ -n "$proxy_pid" ]; then
		kill "$proxy_pid" 2>/dev/null || true
		wait "$proxy_pid" 2>/dev/null || true
	fi
	if [ -f "$work/token" ]; then
		compose "$project" "$data" "$port" down --remove-orphans >/dev/null 2>&1 || true
		compose "$restore_project" "$restore_data" "$restore_port" down --remove-orphans >/dev/null 2>&1 || true
	fi
	docker_cmd rmi "$image" >/dev/null 2>&1 || true
	if [ -d "$work" ]; then
		docker_cmd run --rm --user 0 --entrypoint sh -v "$work:/work" mariadb:10.11 -c 'chmod -R u+rwx /work && chown -R 0:0 /work' >/dev/null 2>&1 || true
		rm -rf "$work"
	fi
}
trap cleanup EXIT

port_free() {
	python3 - "$1" <<'PY'
import socket, sys
s = socket.socket()
s.settimeout(0.3)
try:
    s.connect(("127.0.0.1", int(sys.argv[1])))
except ConnectionRefusedError:
    sys.exit(0)
except OSError:
    sys.exit(1)
else:
    sys.exit(1)
finally:
    s.close()
PY
}

wait_health() {
	pub=$1
	i=0
	while [ "$i" -lt 30 ]; do
		if python3 - "$pub" <<'PY'
import sys, urllib.request
try:
    with urllib.request.urlopen("http://127.0.0.1:" + sys.argv[1] + "/healthz", timeout=2) as resp:
        sys.exit(0 if resp.status == 200 and resp.read() == b"ok" else 1)
except Exception:
    sys.exit(1)
PY
		then
			return 0
		fi
		i=$((i + 1))
		sleep 1
	done
	return 1
}

copy_tree() {
	src=$1
	dest=$2
	if [ ! -d "$dest" ]; then
		mkdir -m 0700 "$dest"
	fi
	docker_cmd run --rm --user 0 --entrypoint sh \
		-v "$src:/from:ro" -v "$dest:/to" mariadb:10.11 \
		-c 'find /to -mindepth 1 -delete && cp -a /from/. /to/ && chown -R 65532:65532 /to' >/dev/null
}

for busy in "$port" "$restore_port" "$proxy_port"; do
	port_free "$busy" || fail "porta $busy ocupada"
done

python3 - "$work/token" "$work/password" <<'PY'
import os, secrets, sys
os.write(os.open(sys.argv[1], os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), secrets.token_urlsafe(24).encode())
os.write(os.open(sys.argv[2], os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), secrets.token_urlsafe(18).encode())
PY

say "compilando o binário linux/$arch"
mkdir -p "$work/build"
(
	cd "$root"
	CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -o "$work/build/herdr-recall-server" ./cmd/recall
)
cp "$root/deploy/Dockerfile" "$work/build/Dockerfile"
docker_cmd build -t "$image" "$work/build" >/dev/null 2>&1

mkdir -m 0700 "$data"
docker_cmd run --rm --user 0 --entrypoint chown -v "$data:/data" mariadb:10.11 65532:65532 /data >/dev/null
install_token "$data"

say "subindo a instância vazia"
compose "$project" "$data" "$port" up -d --pull never --wait --wait-timeout 60
compose "$project" "$data" "$port" stop recall >/dev/null
copy_tree "$data" "$backup_empty"
compose "$project" "$data" "$port" start recall >/dev/null
wait_health "$port" || fail "healthz depois do backup vazio"

say "proxy HTTPS e setup"
python3 - "$proxy_port" "$port" "$work" <<'PY' &
import http.client, os, ssl, sys, urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

listen_port = int(sys.argv[1])
upstream_port = int(sys.argv[2])
work = sys.argv[3]

class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def do_GET(self):
        self.forward()

    def do_POST(self):
        self.forward()

    def forward(self):
        path = urllib.parse.urlsplit(self.path).path
        folded = urllib.parse.unquote(path).lower()
        while "//" in folded:
            folded = folded.replace("//", "/")
        if folded == "/acesso/setup" or folded.startswith("/acesso/setup/"):
            body = b"bloqueado"
            self.send_response(403)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        length = int(self.headers.get("Content-Length", "0"))
        payload = self.rfile.read(length) if length else None
        conn = http.client.HTTPConnection("127.0.0.1", upstream_port, timeout=5)
        headers = {key: value for key, value in self.headers.items() if key.lower() != "host"}
        conn.request(self.command, self.path, body=payload, headers=headers)
        resp = conn.getresponse()
        data = resp.read()
        self.send_response(resp.status)
        for key, value in resp.getheaders():
            if key.lower() == "transfer-encoding":
                continue
            self.send_header(key, value)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)
        conn.close()

    def log_message(self, fmt, *args):
        return

cert = os.path.join(work, "proxy.pem")
key = os.path.join(work, "proxy.key")
status = os.system(
    "openssl req -x509 -newkey rsa:2048 -keyout " + key +
    " -out " + cert + " -days 1 -nodes -subj /CN=localhost " +
    "-addext subjectAltName=IP:127.0.0.1,DNS:localhost >/dev/null 2>&1"
)
if status != 0:
    raise SystemExit(1)
os.chmod(key, 0o600)
ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
ctx.load_cert_chain(cert, key)
server = ThreadingHTTPServer(("127.0.0.1", listen_port), Handler)
server.socket = ctx.wrap_socket(server.socket, server_side=True)
server.serve_forever()
PY
proxy_pid=$!
i=0
while port_free "$proxy_port"; do
	i=$((i + 1))
	if [ "$i" -gt 25 ]; then
		fail "proxy não escutou"
	fi
	sleep 0.2
done

python3 - "$work/token" "$work/password" "$port" "$proxy_port" "$work/proxy.pem" <<'PY'
import json, ssl, sys, urllib.error, urllib.parse, urllib.request

token = open(sys.argv[1], "r").read().strip()
password = open(sys.argv[2], "r").read().strip()
http_base = "http://127.0.0.1:" + sys.argv[3]
https_base = "https://127.0.0.1:" + sys.argv[4]
ctx = ssl.create_default_context()
ctx.load_verify_locations(sys.argv[5])

def call(url, method="GET", data=None, headers=None, tls=False):
    req = urllib.request.Request(url, data=data, method=method, headers=headers or {})
    try:
        with urllib.request.urlopen(req, context=ctx if tls else None, timeout=5) as resp:
            return resp.status, dict(resp.headers), resp.read()
    except urllib.error.HTTPError as err:
        return err.code, dict(err.headers), err.read()

def expect(want, got, label):
    if got != want:
        raise SystemExit(label)

status, _, body = call(http_base + "/healthz")
expect(200, status, "healthz")
if body != b"ok":
    raise SystemExit("healthz corpo")

status, _, _ = call(https_base + "/acesso/setup", tls=True)
expect(403, status, "proxy bloqueia o setup")
form = urllib.parse.urlencode({
    "setup_token": token,
    "password": password,
    "password_confirmation": password,
}).encode()
headers = {"Content-Type": "application/x-www-form-urlencoded"}
status, _, _ = call(https_base + "/acesso/setup", "POST", form, headers, True)
expect(403, status, "proxy bloqueia o post de setup")
status, _, _ = call(http_base + "/acesso/setup", "POST", urllib.parse.urlencode({
    "password": password,
    "password_confirmation": password,
}).encode(), headers)
expect(403, status, "setup sem token")
status, _, _ = call(http_base + "/acesso/setup", "POST", form, headers)
expect(201, status, "setup com token")

status, cookie_headers, _ = call(
    https_base + "/acesso/entrar",
    "POST",
    json.dumps({"password": password}).encode(),
    {"Content-Type": "application/json"},
    True,
)
expect(200, status, "login https")
cookie = ""
for key, value in cookie_headers.items():
    if key.lower() == "set-cookie":
        cookie = value.lower()
if "recall_session=" not in cookie or "secure" not in cookie or "httponly" not in cookie or "samesite=strict" not in cookie:
    raise SystemExit("cookie sem secure httponly samesite")
print("setup, proxy e cookie ok")
PY

say "backup do operador com o serviço parado"
compose "$project" "$data" "$port" stop recall >/dev/null
copy_tree "$data" "$backup_operator"
compose "$project" "$data" "$port" start recall >/dev/null
wait_health "$port" || fail "healthz depois do backup do operador"

say "segunda instância no mesmo banco deve falhar"
set +e
if [ -n "${DOCKER_CONTEXT:-}" ]; then
	second=$(timeout 20 docker --context "$DOCKER_CONTEXT" run --rm -v "$data:/data" "$image" 2>&1)
else
	second=$(timeout 20 docker run --rm -v "$data:/data" "$image" 2>&1)
fi
second_code=$?
set -e
if [ "$second_code" -eq 0 ] || [ "$second_code" -eq 124 ]; then
	fail "segunda instância abriu o banco"
fi
printf '%s\n' "$second" | grep -q "outra instância" || fail "segunda instância não recusou pelo bloqueio"

say "restauração numa instância nova"
copy_tree "$backup_operator" "$restore_data"
compose "$restore_project" "$restore_data" "$restore_port" up -d --pull never --wait --wait-timeout 60
python3 - "$work/password" "$port" "$restore_port" <<'PY'
import json, sys, urllib.request
password = open(sys.argv[1], "r").read().strip()
body = json.dumps({"password": password}).encode()

def login(port):
    req = urllib.request.Request(
        "http://127.0.0.1:" + port + "/acesso/entrar",
        data=body,
        method="POST",
        headers={"Content-Type": "application/json"},
    )
    with urllib.request.urlopen(req, timeout=5) as resp:
        return resp.status

if login(sys.argv[2]) != 200 or login(sys.argv[3]) != 200:
    raise SystemExit("login da restauração")
print("restauração isolada ok")
PY

say "cópia truncada não sobe; a origem permanece"
compose "$restore_project" "$restore_data" "$restore_port" stop recall >/dev/null
docker_cmd run --rm --user 0 --entrypoint sh -v "$restore_data:/data" mariadb:10.11 -c 'truncate -s 32 /data/server.db' >/dev/null
set +e
if [ -n "${DOCKER_CONTEXT:-}" ]; then
	damaged=$(timeout 20 docker --context "$DOCKER_CONTEXT" run --rm -v "$restore_data:/data" "$image" 2>&1)
else
	damaged=$(timeout 20 docker run --rm -v "$restore_data:/data" "$image" 2>&1)
fi
damaged_code=$?
set -e
if [ "$damaged_code" -eq 0 ] || [ "$damaged_code" -eq 124 ]; then
	fail "banco truncado subiu"
fi
python3 - "$work/password" "$port" <<'PY'
import json, sys, urllib.request
password = open(sys.argv[1], "r").read().strip()
req = urllib.request.Request(
    "http://127.0.0.1:" + sys.argv[2] + "/acesso/entrar",
    data=json.dumps({"password": password}).encode(),
    method="POST",
    headers={"Content-Type": "application/json"},
)
with urllib.request.urlopen(req, timeout=5) as resp:
    if resp.status != 200:
        raise SystemExit("origem mudou")
print("origem intacta")
PY

say "rollback da origem para o backup vazio e de volta"
compose "$project" "$data" "$port" stop recall >/dev/null
copy_tree "$backup_empty" "$data"
compose "$project" "$data" "$port" start recall >/dev/null
wait_health "$port" || fail "healthz do rollback vazio"
python3 - "$work/password" "$work/token" "$port" <<'PY'
import json, sys, urllib.error, urllib.parse, urllib.request
password = open(sys.argv[1], "r").read().strip()
token = open(sys.argv[2], "r").read().strip()
base = "http://127.0.0.1:" + sys.argv[3]

def call(path, data, headers):
    req = urllib.request.Request(base + path, data=data, method="POST", headers=headers)
    try:
        with urllib.request.urlopen(req, timeout=5) as resp:
            return resp.status
    except urllib.error.HTTPError as err:
        return err.code

login = call("/acesso/entrar", json.dumps({"password": password}).encode(), {"Content-Type": "application/json"})
if login == 200:
    raise SystemExit("rollback vazio ainda autentica")
print("rollback vazio recusou o login")
PY
compose "$project" "$data" "$port" stop recall >/dev/null
copy_tree "$backup_operator" "$data"
compose "$project" "$data" "$port" start recall >/dev/null
wait_health "$port" || fail "healthz do operador restaurado"
python3 - "$work/password" "$port" <<'PY'
import json, sys, urllib.request
password = open(sys.argv[1], "r").read().strip()
req = urllib.request.Request(
    "http://127.0.0.1:" + sys.argv[2] + "/acesso/entrar",
    data=json.dumps({"password": password}).encode(),
    method="POST",
    headers={"Content-Type": "application/json"},
)
with urllib.request.urlopen(req, timeout=5) as resp:
    if resp.status != 200:
        raise SystemExit("operador restaurado não entra")
print("operador restaurado ok")
PY

say "ensaio isolado concluído"
