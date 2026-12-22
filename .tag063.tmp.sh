#!/bin/sh
set -e
export PATH=$PATH:/usr/local/go/bin
export GOMODCACHE=/tmp/gomodcache GOPATH=/tmp/gopath GOCACHE=/tmp/gocache TMPDIR=/tmp
cd /home/johnny/code/cloudsbit/dsh-patent-writing
npm version 0.6.3 --no-git-tag-version
cd mcp && go vet ./... && go test ./... > /tmp/gt.out 2>&1 && grep -E "ok |FAIL" /tmp/gt.out | head -3
cd ..
git add -A
git commit -q -m "chore: align plugin and MCP versions to 0.6.3"
git tag -a v0.6.3 -m "v0.6.3: prebuilt binary download with SHA256 verification; P1 hardening; version alignment (plugin and MCP both 0.6.3)"
git push origin dev --follow-tags > /tmp/push.out 2>&1
tail -4 /tmp/push.out
git tag -l --format="%(refname:short) -> %(*objectname:short)"