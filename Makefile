.DEFAULT_GOAL := build

GO ?= go
GOOS ?= darwin
GOARCH ?= $(shell $(GO) env GOHOSTARCH)
OUT_DIR ?= dist

PLATFORMS := darwin-amd64 darwin-arm64

.PHONY: build all $(PLATFORMS)

build:
	@case "$(GOOS)-$(GOARCH)" in \
		darwin-amd64|darwin-arm64) ;; \
		*) echo "pctl supports darwin/amd64 and darwin/arm64 only" >&2; exit 2 ;; \
	esac
	mkdir -p "$(OUT_DIR)/$(GOOS)-$(GOARCH)"
	CGO_ENABLED=0 GOOS="$(GOOS)" GOARCH="$(GOARCH)" $(GO) build -trimpath -o "$(OUT_DIR)/$(GOOS)-$(GOARCH)/pctl" .

all: $(PLATFORMS)

$(PLATFORMS):
	$(MAKE) build GOOS=darwin GOARCH=$(patsubst darwin-%,%,$@)
