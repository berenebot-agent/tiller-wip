# syntax=docker/dockerfile:1.7
FROM python:3.13-alpine
WORKDIR /probe
# BuildKit cache mounts make the apk/npm/pip downloads durable across rebuilds,
# so even a clean rebuild (--no-cache) or a changed requirements layer reuses
# the packages we already fetched instead of re-downloading them.
RUN --mount=type=cache,target=/var/cache/apk \
    apk add --no-cache nodejs npm
# npm 7+ keeps its content-addressed store under /root/.npm; caching it means
# the pinned CLI installs are not re-downloaded on a later clean build.
# npm 12 (Alpine) blocks install scripts unless allow-listed: without
# --allow-scripts the claude-code and opencode-ai postinstalls that fetch the
# native binaries never run, leaving stub launchers that fail at exec time.
# Scope the allowance to exactly those two pinned packages.
RUN --mount=type=cache,target=/root/.npm \
    npm install --global \
        --allow-scripts=@anthropic-ai/claude-code,opencode-ai \
        @anthropic-ai/claude-code@2.1.251 \
        @openai/codex@0.150.1 \
        opencode-ai@1.18.25
# Fail the build (not the probe) if a postinstall is ever blocked again.
RUN codex --version && opencode --version && claude --version
COPY requirements.txt .
RUN --mount=type=cache,target=/root/.cache/pip \
    pip install -r requirements.txt
COPY probe.py .
ENTRYPOINT ["python", "/probe/probe.py"]
