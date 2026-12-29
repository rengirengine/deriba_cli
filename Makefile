# This file defines the make targets for building and testing Deriba.
#
#   make              builds bin/deriba (Go) and the daemon deribad (C#). It links the daemon at
#                     lib/deriba/deribad, where bin/deriba finds it as in an installation.
#                     It also builds the notifier app in lib/deriba/DeribaNotifier.app and
#                     the programs lib/deriba/deriba-wifi and lib/deriba/deriba-model on macOS
#                     with Xcode's command line tools.
#   make quick        runs the checks of each commit in less than a minute (see tests/quick.sh)
#   make test         runs lint, test-go and test-csharp
#   make lint         checks the Go, C# and Swift code without running it (see tests/lint.sh)
#   make test-go      runs the Go tests, which include the seeds of the fuzz targets and the tests of the CLI
#                     against a fake daemon
#   make test-csharp  builds bin/deriba and runs the C# tests, whose integration tests use it as the worker
#   make test-race    runs the quick Go tests with the race detector
#   make fuzz         runs each Go fuzz target for FUZZTIME (10s by default)
#   make cross        builds Deriba in dist/ for darwin and linux on arm64 and amd64. It also compiles the
#                     tests of all packages and runs go vet for each platform.
#   make e2e          tests the built programs together, from deriba config init to deriba stop
#   make all-tests    runs test, test-race, fuzz, cross and e2e
#   make sandbox-test runs the login agent of a test app inside the App Sandbox of macOS (see
#                     wiki/developers/app-store.md)
#   make install      installs bin/deriba, lib/deriba/deribad and, on macOS, the notifier app,
#                     the Wi-Fi program and the model program under $(PREFIX)
#   make uninstall    removes bin/deriba and lib/deriba from $(PREFIX)
#   make release      builds the release archive of this platform in dist/ (see wiki/developers/release.md)
#   make wiki         updates the wiki in the command line, the website and the Mac app (see
#                     wiki/README.md)
#   make clean        removes bin, lib, dist and the output of the C# build

GO       ?= go
# The installation script of Microsoft installs .NET in ~/.dotnet, which is usually not in PATH.
DOTNET   ?= $(shell command -v dotnet || echo "$(HOME)/.dotnet/dotnet")
PREFIX   ?= /usr/local
DESTDIR  ?=
FUZZTIME ?= 10s

# git describe provides the version from tags such as v0.9.0 unless VERSION is set. The directive override
# also replaces an empty VERSION on the command line.
ifndef VERSION
override VERSION := $(shell git describe --tags --always --match 'v[0-9]*' 2>/dev/null || echo 0.9.0-dev)
endif

DAEMON      := csharp/build
HINT_GO     := Go is not installed. Install it with brew install go on macOS, or see https://go.dev/doc/install on Linux.
HINT_DOTNET := The .NET SDK is not installed. Install version 10 from https://dotnet.microsoft.com/download.
HINT_LINT   := golangci-lint is not installed. Install it with brew install golangci-lint on macOS, or see https://golangci-lint.run on Linux.

# The .NET SDK sends usage data to Microsoft unless this variable is set.
export DOTNET_CLI_TELEMETRY_OPTOUT := 1
export DOTNET_NOLOGO := 1

.PHONY: all build build-go build-daemon build-notifier build-wifi build-model quick test lint test-go test-csharp test-race fuzz \
        cross e2e all-tests sandbox-test install uninstall release wiki clean

all: build

build: build-go build-daemon build-notifier build-wifi build-model

# `deriba helper install` refuses programs without a signature, and the Go linker signs only programs for arm64.
build-go:
	@command -v $(GO) >/dev/null || { echo "$(HINT_GO)"; exit 1; }
	cd go && CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w -X main.version=$(VERSION) -X main.licensePublicKey=$(DERIBA_LICENSE_PUBLIC_KEY) -X main.website=$(DERIBA_WEBSITE)" -o ../bin/deriba ./cmd/deriba
	@if [ "$$(uname -s)" != Darwin ] || [ "$${GOOS:-darwin}" != darwin ]; then exit 0; fi; \
	codesign --verify bin/deriba 2>/dev/null || codesign --force --sign - bin/deriba

# The daemon is compiled to a native executable, so users do not need to install .NET.
build-daemon:
	@command -v $(DOTNET) >/dev/null || { echo "$(HINT_DOTNET)"; exit 1; }
	cd csharp && $(DOTNET) publish src/Deribad.csproj --configuration Release --output "$(CURDIR)/$(DAEMON)/bin" --verbosity quiet -p:DeribaVersion="$(VERSION)"
	@mkdir -p lib/deriba
	@ln -sfn ../../$(DAEMON) lib/deriba/deribad

# macOS shows notifications posted with osascript as notifications of Script Editor. The notifier app posts
# them as Deriba. The build skips the app when Swift is not installed. The daemon then uses osascript.
build-notifier:
	@if [ "$$(uname -s)" != Darwin ]; then exit 0; fi; \
	if ! xcrun --find swiftc >/dev/null 2>&1; then \
		echo "note: Swift is not installed (xcode-select --install). The daemon posts the desktop notifications with osascript instead of the notifier app."; \
		exit 0; \
	fi; \
	sh contrib/macos/notifier/build.sh lib/deriba "$(VERSION)" >/dev/null

# CoreWLAN cannot be called from Go without cgo, so a Swift program reads the Wi-Fi connection. The build
# skips it when Swift is not installed. Deriba then omits the signal, the channel and the rate.
build-wifi:
	@if [ "$$(uname -s)" != Darwin ]; then exit 0; fi; \
	if ! xcrun --find swiftc >/dev/null 2>&1; then \
		echo "note: Swift is not installed (xcode-select --install). Deriba does not read the Wi-Fi connection without the Wi-Fi program."; \
		exit 0; \
	fi; \
	sh contrib/macos/build-program.sh wifi lib/deriba >/dev/null

# The framework for Apple's language model is available only in Swift. Without this optional program, Deriba
# uses Claude, ChatGPT or its built-in table.
build-model:
	@if [ "$$(uname -s)" != Darwin ] || ! xcrun --find swiftc >/dev/null 2>&1; then exit 0; fi; \
	sh contrib/macos/build-program.sh model lib/deriba >/dev/null

quick:
	@command -v golangci-lint >/dev/null || echo "note: $(HINT_LINT) make quick omits its checks."
	GO='$(GO)' DOTNET='$(DOTNET)' bash tests/quick.sh

test: lint test-go test-csharp

lint:
	@command -v golangci-lint >/dev/null || { echo "$(HINT_LINT)"; exit 1; }
	@command -v $(DOTNET) >/dev/null || { echo "$(HINT_DOTNET)"; exit 1; }
	DOTNET='$(DOTNET)' bash tests/lint.sh

test-go:
	cd go && $(GO) test -count=1 ./...

test-csharp: build-go
	@command -v $(DOTNET) >/dev/null || { echo "$(HINT_DOTNET)"; exit 1; }
	cd csharp && DERIBA_TEST_WORKER_PROGRAM="$(CURDIR)/bin/deriba" $(DOTNET) test tests/Deribad.Tests.csproj

test-race:
	cd go && CGO_ENABLED=1 $(GO) test -race -short -count=1 ./...

fuzz:
	FUZZTIME=$(FUZZTIME) bash tests/fuzz.sh

cross:
	bash tests/cross/check.sh dist

e2e: build
	bash tests/e2e/run.sh bin/deriba

all-tests: test test-race fuzz cross e2e

sandbox-test: build
	sh contrib/macos/appstore/sandbox-test.sh

install: build
	install -d "$(DESTDIR)$(PREFIX)/bin" "$(DESTDIR)$(PREFIX)/lib/deriba"
	install -m 0755 bin/deriba "$(DESTDIR)$(PREFIX)/bin/deriba"
	rm -rf "$(DESTDIR)$(PREFIX)/lib/deriba/deribad"
	cp -R $(DAEMON) "$(DESTDIR)$(PREFIX)/lib/deriba/deribad"
	rm -rf "$(DESTDIR)$(PREFIX)/lib/deriba/DeribaNotifier.app"
	if [ -d lib/deriba/DeribaNotifier.app ]; then \
		cp -R lib/deriba/DeribaNotifier.app "$(DESTDIR)$(PREFIX)/lib/deriba/"; \
	fi
	for program in deriba-wifi deriba-model; do \
		if [ -f lib/deriba/$$program ]; then \
			install -m 0755 lib/deriba/$$program "$(DESTDIR)$(PREFIX)/lib/deriba/$$program"; \
		fi; \
	done
	@echo "Deriba is installed. Next, run deriba config init && deriba config check && deriba start"

uninstall:
	rm -f "$(DESTDIR)$(PREFIX)/bin/deriba"
	rm -rf "$(DESTDIR)$(PREFIX)/lib/deriba"

release: build
	VERSION="$(VERSION)" sh contrib/release/package.sh dist

wiki:
	@sh wiki/update.sh

clean:
	rm -rf bin lib dist csharp/build csharp/src/bin csharp/src/obj csharp/tests/bin csharp/tests/obj \
		csharp/tests/InventedWorker/bin csharp/tests/InventedWorker/obj
