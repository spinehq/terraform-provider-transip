# tfplugindocs is pinned as a tool in go.mod, so go.sum verifies it offline
# and Dependabot keeps it current.
TFPLUGINDOCS = go tool tfplugindocs

default: fmt lint install generate

build:
	go build -v ./...

install: build
	go install -v ./...

lint:
	golangci-lint run

# Formats the examples and regenerates docs/ from schema descriptions.
generate:
	terraform fmt -recursive ./examples/
	$(TFPLUGINDOCS) generate --provider-name transip

docs-validate:
	$(TFPLUGINDOCS) validate --provider-name transip

fmt:
	gofmt -s -w -e .

test:
	go test -v -cover -timeout=120s -parallel=10 ./...

# Acceptance tests use the TransIP demo account by default. Tests that order,
# upgrade or cancel billable resources also need TRANSIP_ACC_BILLABLE=1.
testacc:
	TF_ACC=1 go test -v -cover -timeout 120m ./...

.PHONY: fmt lint test testacc build install generate docs-validate
