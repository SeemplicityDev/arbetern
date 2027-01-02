# Session image: the arbetern-session supervisor, opencode, and the tools runner/tools.yaml lists.
# Build from the repository root:
#   docker buildx build -f runner/Dockerfile --platform linux/arm64,linux/amd64 .
# runner/tools.local.yaml (git-ignored) adds tools for one deployment, and
# --build-context runner-inputs=<dir> hands each tool the files in <dir>/<tool name>.

FROM --platform=$BUILDPLATFORM golang:1.27-trixie@sha256:0265811751813d84b20ece57dc7af6c2f9832595c5e8dc3d138f05aca9f9bf28 AS supervisor
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w" -o /out/arbetern-session ./cmd/arbetern-session

FROM supervisor AS tools
ARG TARGETARCH
RUN go run ./cmd/runner-tools -arch "$TARGETARCH" -out /out/tools -local runner/tools.local.yaml runner/tools.yaml

FROM --platform=$BUILDPLATFORM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0 AS fetch
RUN set -eux; \
    apt-get update; \
    apt-get install -y --no-install-recommends ca-certificates curl; \
    rm -rf /var/lib/apt/lists/*
WORKDIR /download

FROM fetch AS opencode
ARG TARGETARCH
ARG OPENCODE_VERSION=2.4.3
ARG OPENCODE_ARM64_URL=https://registry.npmjs.org/@opencode/cli-linux-arm64/-/cli-linux-arm64-${OPENCODE_VERSION}.tgz
ARG OPENCODE_ARM64_INTEGRITY=sha512-oDzDRdet9y+pKrhpKpbLxBgijo21QmnrXyj5FpkZYCrnCa/vU1Jq9dVDJDpX1iggM4vn0TRbwUvE4CzlxwgcgA==
ARG OPENCODE_AMD64_URL=https://registry.npmjs.org/@opencode/cli-linux-x64/-/cli-linux-x64-${OPENCODE_VERSION}.tgz
ARG OPENCODE_AMD64_INTEGRITY=sha512-omqmwxOaacxdw7hsHRZ2d7MX6ivX0iUUBX3WxUIrCXwcliFW9xcnkj86Mn+Cd4PMnc1ACqMKDcOJKjVEIO8NaA==
# The integrity strings are the npm registry's: "sha512-" plus the digest in base64, which sha512sum reads only as hex.
RUN set -eu; \
    case "$TARGETARCH" in \
        arm64) url="$OPENCODE_ARM64_URL"; integrity="$OPENCODE_ARM64_INTEGRITY" ;; \
        amd64) url="$OPENCODE_AMD64_URL"; integrity="$OPENCODE_AMD64_INTEGRITY" ;; \
        *) echo "unsupported TARGETARCH '$TARGETARCH'" >&2; exit 1 ;; \
    esac; \
    case "$integrity" in \
        sha512-*) ;; \
        *) echo "the opencode integrity for $TARGETARCH is not a sha512 one" >&2; exit 1 ;; \
    esac; \
    digest="$(printf '%s' "${integrity#sha512-}" | base64 -d | od -An -v -tx1 | tr -d ' \n')"; \
    printf '%s\n' "$digest" | grep -Eqx '[0-9a-f]{128}' \
        || { echo "the opencode integrity for $TARGETARCH does not decode to 64 bytes" >&2; exit 1; }; \
    curl -fsSL "$url" -o opencode.tgz; \
    printf '%s  opencode.tgz\n' "$digest" | sha512sum --check --strict -; \
    tar -xzf opencode.tgz package/bin/opencode; \
    install -D -m 0555 package/bin/opencode /out/opencode

# Empty unless the build passes --build-context runner-inputs=<dir>.
FROM scratch AS runner-inputs

FROM --platform=$BUILDPLATFORM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0 AS layout
COPY --from=opencode /out/opencode /opt/arbetern/bin/
RUN chown -R root:root /opt/arbetern && chmod -R 0555 /opt/arbetern

FROM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0
RUN set -eux; \
    apt-get update; \
    DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends ca-certificates git ripgrep; \
    rm -rf /var/lib/apt/lists/*; \
    groupadd --gid 10001 runner; \
    useradd --uid 10001 --gid 10001 --no-log-init --create-home --home-dir /home/runner --shell /bin/bash runner; \
    git config --system --add safe.directory '*'
# Copying /opt (not /opt/arbetern) keeps the 0555 mode on /opt/arbetern itself.
COPY --from=layout /opt/ /opt/
RUN --mount=type=bind,from=tools,source=/out/tools,target=/run/tools \
    --mount=type=bind,from=runner-inputs,target=/run/runner-inputs \
    set -eu; \
    apt-get update; \
    DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends $(cat /run/tools/packages); \
    for step in /run/tools/steps/*.sh; do \
        [ -f "$step" ] || continue; \
        echo "runner tool ${step##*/}"; \
        sh "$step"; \
    done; \
    if [ -s /run/tools/build-only ]; then \
        DEBIAN_FRONTEND=noninteractive apt-get purge -y --auto-remove $(cat /run/tools/build-only); \
    fi; \
    rm -rf /var/lib/apt/lists/*; \
    install -m 0444 /run/tools/session.env /opt/arbetern/session.env; \
    ln -s /opt/arbetern/bin/arbetern-session /usr/local/bin/arbetern-session
ENV ARBETERN_OPENCODE_BIN=/opt/arbetern/bin/opencode
# Light sessions mount no volume here and run on a read-only root, so the directory has to exist in the image.
WORKDIR /workspace
# The supervisor changes with most commits. As the last layer it is the only one a rebuild replaces, so the tools
# are not installed again and a node that has them pulls only this layer.
COPY --from=supervisor --chmod=0555 /out/arbetern-session /opt/arbetern/bin/arbetern-session
USER 10001:10001
ENTRYPOINT ["/opt/arbetern/bin/arbetern-session"]
