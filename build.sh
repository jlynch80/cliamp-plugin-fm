#!/bin/sh
# Build the helper and the plugin. Uses mise if Go does not run.
set -e
cd "$(dirname "$0")"
run=
go version >/dev/null 2>&1 || run="mise exec go@1.27.5 --"
mkdir -p "$HOME/.local/bin"
# A running helper keeps its old file, so replace the file in one step.
(cd helper && $run go build -trimpath -ldflags=-s -o "$HOME/.local/bin/.cliamp-fm.new" .)
mv "$HOME/.local/bin/.cliamp-fm.new" "$HOME/.local/bin/cliamp-fm"
$run cliamp plugins build fm
cp fm/fm.wasm fm.wasm # cliamp installs this file from GitHub
