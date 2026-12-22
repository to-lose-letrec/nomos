# nomos — self-contained container. Bundles the one external runtime dependency
# (z3), so an evaluator runs the soundness gate, the demo, and checks on their
# own specs with zero local setup. The module has one direct third-party
# dependency (github.com/prometheus/client_golang), so the build stage needs
# network access to download modules; go.sum is copied and required.

# ---- build stage ----
FROM golang:1-bookworm AS build
WORKDIR /src
COPY . .
# The version "nomos version" reports; a release passes the tag.
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -ldflags="-s -w -X main.version=${VERSION}" -o /out/nomos ./cmd/nomos

# ---- runtime stage ----
FROM debian:bookworm-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends z3 ca-certificates \
 && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/nomos /usr/local/bin/nomos

# Default to the help text; override with any subcommand, e.g.
#   docker run --rm nomos:local corpus matrix --gate      # verify soundness
#   docker run --rm nomos:local demo                      # the 4-act story
#   docker run --rm -v "$PWD:/specs" -e ANTHROPIC_API_KEY nomos:local \
#       check --llm-backend anthropic /specs/spec.md       # check your spec
ENTRYPOINT ["nomos"]
CMD ["--help"]
