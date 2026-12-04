.PHONY: test check modernize build tidy fmt record record-cli models example \
	site-install site-dev site-build site-preview site-check site-test site-demo site-og \
	docs-links

# MODULES lists the directory of each module. go.work joins them, but
# ./... stops at the root of a nested module, so each target runs in
# each module.
MODULES := . pkg/agent/acp pkg/agent/agy pkg/ai/anthropic pkg/ai/chatgpt pkg/ai/elevenlabs pkg/ai/fal pkg/ai/fireworks pkg/ai/gemini pkg/ai/higgsfield pkg/ai/openai pkg/ai/openaichat pkg/ai/openrouter pkg/catalog/env examples cmd/gopi cmd/modelsync

# Run the tests. Pass flags to go test with ARGS, for example
# `make test ARGS="-run TestStreamText -v"`. To test some packages only,
# set PKGS, for example `make test PKGS=./pkg/ai/anthropic/...`.
PKGS ?=

test:
ifdef PKGS
	go test $(PKGS) $(ARGS)
else
	@for m in $(MODULES); do (cd $$m && go test ./... $(ARGS)) || exit 1; done
endif

# Tidy each module, vet the code, and fail on any file that gofmt would
# change.
check: tidy
	@for m in $(MODULES); do (cd $$m && go vet ./...) || exit 1; done
	@files="$$(gofmt -l .)"; \
	if [ -n "$$files" ]; then \
		echo "gofmt: these files need formatting:"; \
		echo "$$files"; \
		exit 1; \
	fi

# Apply the fixes of go fix in each module. To print the fixes as a
# diff and change no file, run `make modernize ARGS=-diff`. The target
# runs each module, then fails if one module failed.
modernize:
	@status=0; for m in $(MODULES); do (cd $$m && go fix $(ARGS) ./...) || status=1; done; exit $$status

# Format every Go file in place.
fmt:
	gofmt -w .

# Build every binary under cmd/ into .bin/. Each command is its own
# module, so ./cmd/... matches no package of the root module. The target
# names each command, and go.work resolves it.
build:
	mkdir -p .bin
	go build -o .bin/ ./cmd/gopi

tidy:
	@for m in $(MODULES); do (cd $$m && go mod tidy) || exit 1; done

# Re-record the fixtures of one provider package. Set PKG to its
# directory under pkg/ai, for example `make record PKG=anthropic`. The
# target reads the keys from .envrc, if the file exists.
#
#   anthropic   needs ANTHROPIC_API_KEY, or OPENROUTER_API_KEY to record
#               from OpenRouter. ANTHROPIC_BASE_URL selects another
#               compatible API.
#
#   openai,
#   openaichat  needs OPENAI_API_KEY, or OPENROUTER_API_KEY to record
#               from OpenRouter. OPENAI_BASE_URL selects another
#               compatible API. The Fireworks test of openaichat
#               needs FIREWORKS_API_KEY.
#
# Set RUN to record some tests only, for example RUN=TestStreamText. A
# recording has the name of its test with each / as _, so the target
# changes / to _ in the pattern for -httprecord.
PKG ?= anthropic
RUN ?= .
record:
	@set -a; if [ -f .envrc ]; then . ./.envrc; fi; set +a; \
	cd pkg/ai/$(PKG) && go test . -httprecord='$(subst /,_,$(RUN))' -run='$(RUN)'

# Re-record the stdio traces of one CLI agent package. Set AGENT to its
# directory under pkg/agent, for example `make record-cli AGENT=codex`.
# The CLI must be installed and logged in.
#
#   codex    runs `codex app-server`
#   claude   runs `claude` in stream-json mode
#   agy      runs `agy acp`
#
# RUN selects the tests and the trace files, so a recorded test names
# its trace after itself: TestRecorded writes testdata/TestRecorded.trace.
# Without RUN, the target records TestRecorded only, because the other
# traces are hand-written.
AGENT ?= codex
CLIRUN = $(if $(filter command line environment,$(origin RUN)),$(RUN),TestRecorded)
record-cli:
	go test ./pkg/agent/$(AGENT) -clirecord='$(CLIRUN)' -run='$(CLIRUN)'

# Update models.json from the model lists of the providers and
# the drivers, and from models.dev. IDS limits the IDs, for example
# `make models IDS=openrouter,fireworks`. PRUNE=1 removes a model that its
# list leaves out. OFFLINE=1 calls no list and no models.dev, and only
# removes the old versions. A provider lists with its key, and a driver
# with its CLI on the PATH. Review the diff before you commit it.
models:
	go run ./cmd/modelsync -file models.json -ids '$(IDS)' $(if $(PRUNE),-prune) $(if $(OFFLINE),-offline)

# Build one program of examples/ to .bin and run it, with the keys of
# .envrc. Set NAME, for example `make example NAME=make-a-decision`.
example:
	go build -o .bin/$(NAME) ./examples/$(NAME)
	@set -a; if [ -f .envrc ]; then . ./.envrc; fi; set +a; .bin/$(NAME)

# The site lives in web/. Its README has the layout.
site-install:
	cd web && pnpm install

site-dev:
	cd web && pnpm dev

site-build:
	cd web && pnpm build

site-preview:
	cd web && pnpm preview

site-check:
	cd web && pnpm check

site-test:
	cd web && pnpm test

# Record the events of the landing page. The target builds the demo
# program, runs it, stops it during a tool call, and runs it again. Run
# it after a change to the demo or to the events of an agent.
site-demo:
	go build -o .bin/landing-demo ./examples/landing/demo
	node web/scripts/record-demo.mjs .bin/landing-demo web/src/data/demo.json

# Render the cover of the site, the social card and the banner of the
# README, from web/design/og/og.html to web/public/og.png. It needs Google
# Chrome. Run it after a change to the cover.
site-og:
	node web/scripts/render-og.mjs web/design/og/og.html web/public/og.png

# Every internal link in the developer docs and in the site pages is a
# relative path to a file that exists. Then it resolves on GitHub, and
# the site build turns a page link into a route.
docs-links:
	node web/scripts/check-links.mjs docs
	node web/scripts/check-links.mjs web/src/content/docs
