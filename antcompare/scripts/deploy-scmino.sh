#!/bin/sh
# Builds antcompare for scmino (linux/arm64) and copies it with start-test.sh to
# ~/antcompare on scmino. The secrets in ~/.config/stationa and the ssh key for
# bwpc are set up once by hand (README, "Running on scmino").
set -eu
cd "$(dirname "$0")/.."
HOST="${DEPLOY_HOST:-io@scmino}"
go vet ./...
go test ./...
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o dist/antcompare-linux-arm64 ./cmd/antcompare
ssh -o BatchMode=yes "$HOST" 'mkdir -p ~/antcompare'
scp -q dist/antcompare-linux-arm64 "$HOST:antcompare/antcompare.new"
scp -q scripts/start-test.sh "$HOST:antcompare/start-test.sh"
ssh -o BatchMode=yes "$HOST" 'cd ~/antcompare && chmod 755 antcompare.new start-test.sh && mv antcompare.new antcompare && ./antcompare test -h 2>&1 | head -1'
echo "deployed to $HOST:~/antcompare"
