#!/bin/sh
set -eu

if [ "$#" -ne 0 ]; then
	printf '%s\n' 'Uso: sh deploy/build-image.sh' >&2
	exit 2
fi

root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"
tag=${RECALL_IMAGE_TAG:-herdr-recall}
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

docker_cmd() {
	if [ -n "${DOCKER_CONTEXT:-}" ]; then
		docker --context "$DOCKER_CONTEXT" "$@"
	else
		docker "$@"
	fi
}

for arch in amd64 arm64; do
	dir=$work/$arch
	mkdir "$dir"
	CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -o "$dir/herdr-recall-server" ./cmd/recall
	cp "$root/deploy/Dockerfile" "$dir/Dockerfile"
	docker_cmd build --platform "linux/$arch" -t "$tag:linux-$arch" "$dir"
	got=$(docker_cmd image inspect --format '{{.Os}}/{{.Architecture}}' "$tag:linux-$arch")
	if [ "$got" != "linux/$arch" ]; then
		printf '%s\n' "arquitetura da imagem: $got" >&2
		exit 1
	fi
	printf '%s\n' "$tag:linux-$arch linux/$arch"
done
