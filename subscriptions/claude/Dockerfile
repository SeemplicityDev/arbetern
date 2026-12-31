# The image of a Claude subscription's pod: Claude Code as Anthropic publishes it, on a bare system.
# Build from the repository root:
#   docker buildx build -f subscriptions/claude/Dockerfile --platform linux/arm64,linux/amd64 .
# The server brings the scripts that run in it (setup.sh, ask.sh, tools.sh), and they are written for this version.

FROM --platform=$BUILDPLATFORM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0 AS fetch
RUN set -eux; \
    apt-get update; \
    apt-get install -y --no-install-recommends ca-certificates curl; \
    rm -rf /var/lib/apt/lists/*
WORKDIR /download
ARG TARGETARCH
ARG CLAUDE_CODE_VERSION=2.1.352
ARG CLAUDE_CODE_ARM64_INTEGRITY=sha512-O81z5EDWzCrJ6dHF53qDSODrD3Y2wnX2LkNanvryS9e3kkXXYQHiX4kdUQEgDz5ajDT/+sL1XZSpiw7nBIt7EQ==
ARG CLAUDE_CODE_AMD64_INTEGRITY=sha512-vQxyky4iTGbBPk9U8I4LGM7TR7M2pqfxhuMtGp5naZCjBB6nPeCOs61EgMmPrcGwq89/Q9EjNnOV9U1rCVWzBQ==
# The integrity strings are the npm registry's: "sha512-" plus the digest in base64, which sha512sum reads only as hex.
RUN set -eu; \
    case "$TARGETARCH" in \
        arm64) package=claude-code-linux-arm64; integrity="$CLAUDE_CODE_ARM64_INTEGRITY" ;; \
        amd64) package=claude-code-linux-x64; integrity="$CLAUDE_CODE_AMD64_INTEGRITY" ;; \
        *) echo "unsupported TARGETARCH '$TARGETARCH'" >&2; exit 1 ;; \
    esac; \
    digest="$(printf '%s' "${integrity#sha512-}" | base64 -d | od -An -v -tx1 | tr -d ' \n')"; \
    curl -fsSL --retry 5 --retry-all-errors "https://registry.npmjs.org/@anthropic-ai/$package/-/$package-$CLAUDE_CODE_VERSION.tgz" -o claude.tgz; \
    printf '%s  claude.tgz\n' "$digest" | sha512sum --check --strict -; \
    tar -xzf claude.tgz; \
    install -D -m 0555 package/claude /out/claude

FROM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0
RUN set -eux; \
    apt-get update; \
    DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends ca-certificates; \
    rm -rf /var/lib/apt/lists/*; \
    groupadd --gid 10001 cli; \
    useradd --uid 10001 --gid 10001 --no-log-init --create-home --home-dir /home/cli --shell /bin/sh cli; \
    mkdir /workspace
COPY --from=fetch /out/claude /usr/local/bin/claude
WORKDIR /workspace
USER 10001:10001
CMD ["claude", "--version"]
