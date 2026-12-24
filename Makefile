SHELL := /bin/sh
VERSION ?= 0.5.0
IMAGE ?= iqd:$(VERSION)
GO ?= go

.PHONY: all build build-windows test vet verify lint ci image up down logs clean

all: verify build

build:
	mkdir -p bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w -X main.buildVersion=$(VERSION)" -o bin/iqd ./cmd/iqd

# Нативная Windows-сборка (IQD-WIN-001/014): тот же iqd.exe, кросс-компиляция без CGO.
build-windows:
	mkdir -p bin
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w -X main.buildVersion=$(VERSION)" -o bin/iqd.exe ./cmd/iqd

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

# Проверки канона: линтер правил, исполняемая модель, схема манифеста и ledger.
verify:
	python3 tools/lint_canon.py
	python3 spec/state_model.py
	python3 tools/check_schemas.py

lint:
	@test -z "$$(gofmt -l cmd internal)" || (echo "gofmt:"; gofmt -l cmd internal; exit 1)

ci: lint vet test verify

image:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE) .

up:
	./run_local.sh up

down:
	./run_local.sh down

logs:
	./run_local.sh logs

clean:
	rm -rf bin
