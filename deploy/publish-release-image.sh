#!/bin/sh
set -eu

if [ "$#" -ne 0 ]; then
	printf '%s\n' 'Uso: sh deploy/publish-release-image.sh' >&2
	exit 2
fi

tag=${TAG:-}
repository=${GITHUB_REPOSITORY:-}
token=${GITHUB_TOKEN:-}
if ! printf '%s\n' "$tag" | grep -Eq '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'; then
	printf '%s\n' 'Versão inválida.' >&2
	exit 2
fi
if [ -z "$repository" ] || [ -z "$token" ]; then
	printf '%s\n' 'GITHUB_REPOSITORY e GITHUB_TOKEN são obrigatórios.' >&2
	exit 2
fi

owner=${GITHUB_REPOSITORY_OWNER:-${repository%%/*}}
name=$(printf '%s' "$repository" | tr '[:upper:]' '[:lower:]')
image="ghcr.io/$name"
root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"

printf '%s' "$token" | docker login ghcr.io --username "$owner" --password-stdin >/dev/null

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
for arch in amd64 arm64; do
	dir=$work/$arch
	mkdir "$dir"
	CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -ldflags "-s -w -X main.version=$tag" -o "$dir/herdr-recall-server" ./cmd/recall
	cp "$root/deploy/Dockerfile" "$dir/Dockerfile"
	docker buildx build --platform "linux/$arch" --push -t "$image:$tag-$arch" "$dir"
done

docker buildx imagetools create -t "$image:$tag" "$image:$tag-amd64" "$image:$tag-arm64"

pkg=${name#*/}
code=$(curl -sS -o /tmp/herdr-recall-package-visibility -w '%{http_code}' \
	-X PATCH \
	-H "Authorization: Bearer $token" \
	-H "Accept: application/vnd.github+json" \
	-H "X-GitHub-Api-Version: 2022-11-28" \
	"https://api.github.com/user/packages/container/$pkg" \
	-d '{"visibility":"public"}') || code=000
rm -f /tmp/herdr-recall-package-visibility
printf '%s\n' "visibilidade HTTP $code"

docker logout ghcr.io >/dev/null 2>&1 || true
if ! docker buildx imagetools inspect "$image:$tag"; then
	printf '%s\n' 'A imagem não está pública. No GitHub, abra o pacote e marque a visibilidade como pública.' >&2
	exit 1
fi
