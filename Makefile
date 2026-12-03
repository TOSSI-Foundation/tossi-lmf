# SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
# SPDX-FileCopyrightText: 2026 TOSSI Foundation
# SPDX-License-Identifier: Apache-2.0

VERSION ?= dev
IMAGE   ?= tossi/lmf:$(VERSION)

.PHONY: all build test lint image clean

all: build

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w $(TOSSI_LDFLAGS)" -o bin/lmf ./cmd/lmf

test:
	go test -race ./...

lint:
	golangci-lint run ./...

image:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE) .

clean:
	rm -rf bin
