#!/bin/bash

# Run this script from its directory, so that feedme_badgerpb4.proto is where it's expected to
# be.

go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.31.0
protoc --go_out=. --go_opt=paths=source_relative feedme_badgerpb4.proto
