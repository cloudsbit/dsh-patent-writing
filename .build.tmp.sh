#!/bin/sh
export PATH=$PATH:/usr/local/go/bin
export GOMODCACHE=/tmp/gomodcache GOPATH=/tmp/gopath GOCACHE=/tmp/gocache TMPDIR=/tmp
cd /home/johnny/code/cloudsbit/dsh-patent-writing/mcp
gofmt -w internal/patent/client.go && go build ./... && echo BUILD_OK