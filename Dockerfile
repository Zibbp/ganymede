ARG TWITCHDOWNLOADER_VERSION="1.56.7"
ARG TWITCHDOWNLOADER_SHA256_X64="a56853b291b096687c3bb67f747959cea9b58695fb578a4e5719315f14931926"
ARG TWITCHDOWNLOADER_SHA256_ARM64="75973c20d80ef4289c4db5065bd17148115d3e01e718b326d097a71113f73d7f"
ARG YT_DLP_VERSION="2026.12.12"
ARG YT_DLP_COMMIT="86991dfea6bcfd83eb25c29579026f60460aed13"
ARG FFMPEG_VERSION="9.1"
ARG GOSU_VERSION="1.20"
ARG GOSU_SHA256_X64="b1892636c281590f34bc63c1118f058cd9de66c4ea463772e3909672d8b302ac"
ARG GOSU_SHA256_ARM64="c216cb762520edb5ab0acb21cb9bc4bcc5f1544d365e8952a21514f04ea233ee"

#
# API Build
#
FROM golang:1.27.5-bookworm AS build-api
ARG GIT_SHA
ARG GIT_TAG
ENV GIT_SHA=$GIT_SHA
ENV GIT_TAG=$GIT_TAG
RUN echo "GIT_SHA=$GIT_SHA"
RUN echo "GIT_TAG=$GIT_TAG"
RUN apt update && apt install -y make git
WORKDIR /app
COPY . .
RUN make build_server build_worker

#
# Build yt-dlp
#
FROM python:3.15-bookworm AS build-yt-dlp
ARG YT_DLP_VERSION
ARG YT_DLP_COMMIT

WORKDIR /app
RUN apt-get update && apt-get install -y --no-install-recommends \
    git build-essential libffi-dev libssl-dev python3-dev zip pandoc \
    && rm -rf /var/lib/apt/lists/*

RUN pip install --no-cache-dir requests==2.34.2 --break-system-packages
# Clone yt-dlp at the pinned commit and verify the expected commit hash.
RUN git clone --depth 1 --branch ${YT_DLP_VERSION} https://github.com/yt-dlp/yt-dlp.git /app/yt-dlp \
    && test "$(git -C /app/yt-dlp rev-parse HEAD)" = "${YT_DLP_COMMIT}"
# Copy patch for Twitch Ganymede 
#COPY ganymede_twitch_yt_dlp_git.patch /tmp/ganymede_twitch_yt_dlp_git.patch
WORKDIR /app/yt-dlp
#RUN git apply /tmp/ganymede_twitch_yt_dlp_git.patch
# Build
RUN make

#
# API Tools
#
FROM debian:bookworm-slim AS tools

ARG YT_DLP_VERSION

WORKDIR /tmp
RUN apt-get update && apt-get install -y --no-install-recommends \
    unzip git ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*

# Download TwitchDownloader for the correct platform and verify its digest.
ARG TWITCHDOWNLOADER_VERSION
ARG TWITCHDOWNLOADER_SHA256_X64
ARG TWITCHDOWNLOADER_SHA256_ARM64

RUN set -eux; \
    case "$(uname -m)" in \
      x86_64) TWITCHDOWNLOADER_URL="https://github.com/lay295/TwitchDownloader/releases/download/${TWITCHDOWNLOADER_VERSION}/TwitchDownloaderCLI-${TWITCHDOWNLOADER_VERSION}-Linux-x64.zip"; TWITCHDOWNLOADER_SHA256="${TWITCHDOWNLOADER_SHA256_X64}" ;; \
      aarch64) TWITCHDOWNLOADER_URL="https://github.com/lay295/TwitchDownloader/releases/download/${TWITCHDOWNLOADER_VERSION}/TwitchDownloaderCLI-${TWITCHDOWNLOADER_VERSION}-LinuxArm64.zip"; TWITCHDOWNLOADER_SHA256="${TWITCHDOWNLOADER_SHA256_ARM64}" ;; \
      *) echo "Unsupported architecture: $(uname -m)" >&2; exit 1 ;; \
    esac; \
    echo "Download URL: $TWITCHDOWNLOADER_URL"; \
    curl -fSL "$TWITCHDOWNLOADER_URL" -o twitchdownloader.zip; \
    echo "${TWITCHDOWNLOADER_SHA256}  twitchdownloader.zip" | sha256sum -c -; \
    unzip twitchdownloader.zip; \
    rm twitchdownloader.zip

# Install yt-dlp
COPY --from=build-yt-dlp /app/yt-dlp/yt-dlp /usr/local/bin/yt-dlp

#
# FFmpeg (static build, latest stable - Debian's ffmpeg is very old)
# Uses BtbN's stable latest alias and verifies the selected artifact against
# the SHA256 manifest published with that release.
#
FROM debian:bookworm-slim AS ffmpeg
ARG FFMPEG_VERSION

WORKDIR /tmp
RUN apt-get update && apt-get install -y --no-install-recommends \
    curl xz-utils ca-certificates \
    && rm -rf /var/lib/apt/lists/*

RUN set -eux; \
    ARCH="$(uname -m)"; \
    case "$ARCH" in \
      x86_64) FFMPEG_ARCH="linux64" ;; \
      aarch64) FFMPEG_ARCH="linuxarm64" ;; \
      *) echo "Unsupported architecture: $ARCH" >&2; exit 1 ;; \
    esac; \
    FFMPEG_TAR="ffmpeg-n${FFMPEG_VERSION}-latest-${FFMPEG_ARCH}-gpl-${FFMPEG_VERSION}.tar.xz"; \
    FFMPEG_RELEASE_URL="https://github.com/BtbN/FFmpeg-Builds/releases/download/latest"; \
    echo "Downloading ${FFMPEG_TAR} (FFmpeg ${FFMPEG_VERSION}, ${ARCH}) from BtbN latest release"; \
    curl -fSL "${FFMPEG_RELEASE_URL}/${FFMPEG_TAR}" -o "${FFMPEG_TAR}"; \
    curl -fSL "${FFMPEG_RELEASE_URL}/checksums.sha256" -o ffmpeg-checksums.sha256; \
    CHECKSUM_LINE="$(awk -v file="${FFMPEG_TAR}" '$2 == file { print }' ffmpeg-checksums.sha256)"; \
    if [ -z "$CHECKSUM_LINE" ]; then echo "checksum entry not found for ${FFMPEG_TAR}" >&2; exit 1; fi; \
    echo "$CHECKSUM_LINE" | sha256sum -c -; \
    mkdir -p /tmp/ffmpeg-extract; \
    tar -xJf "${FFMPEG_TAR}" -C /tmp/ffmpeg-extract --strip-components=1; \
    cp /tmp/ffmpeg-extract/bin/ffmpeg /usr/local/bin/ffmpeg; \
    cp /tmp/ffmpeg-extract/bin/ffprobe /usr/local/bin/ffprobe; \
    chmod +x /usr/local/bin/ffmpeg /usr/local/bin/ffprobe; \
    rm -rf "/tmp/${FFMPEG_TAR}" /tmp/ffmpeg-checksums.sha256 /tmp/ffmpeg-extract; \
    ffmpeg -version; \
    ffprobe -version

#
# Frontend base
#
FROM node:26-alpine AS base-frontend

# Install dependencies only when needed
FROM node:26-alpine AS deps

RUN apk add --no-cache libc6-compat
WORKDIR /app

COPY frontend/package.json frontend/package-lock.json* ./
RUN \
    if [ -f yarn.lock ]; then yarn --frozen-lockfile; \
    elif [ -f package-lock.json ]; then npm ci; \
    elif [ -f pnpm-lock.yaml ]; then corepack enable pnpm && pnpm i --frozen-lockfile; \
    else echo "Lockfile not found." && exit 1; \
    fi

#
# Frontend build
#
FROM node:26-alpine AS build-frontend

WORKDIR /app
COPY --from=deps /app/node_modules ./node_modules
COPY frontend/. .

ENV NEXT_TELEMETRY_DISABLED=1

RUN \
    if [ -f yarn.lock ]; then yarn run build; \
    elif [ -f package-lock.json ]; then npm run build; \
    elif [ -f pnpm-lock.yaml ]; then corepack enable pnpm && pnpm run build; \
    else echo "Lockfile not found." && exit 1; \
    fi

#
# Tests stage. Includes dependencies required for tests
#
FROM golang:1.27.5-bookworm AS tests

RUN apt-get update && apt-get install -y --no-install-recommends python3 python3-pip make git libicu72 libfontconfig1

# Copy ffmpeg/ffprobe (latest static build)
COPY --from=ffmpeg /usr/local/bin/ffmpeg /usr/local/bin/ffmpeg
COPY --from=ffmpeg /usr/local/bin/ffprobe /usr/local/bin/ffprobe

# Setup fonts (if present)
RUN if [ -d /usr/share/fonts ]; then chmod 644 /usr/share/fonts/* && chmod -R a+rX /usr/share/fonts; fi

# Copy TwitchDownloaderCLI
COPY --from=tools /tmp/TwitchDownloaderCLI /usr/local/bin/
RUN chmod +x /usr/local/bin/TwitchDownloaderCLI

# Copy and install yt-dlp
COPY --from=tools /usr/local/bin/yt-dlp /usr/local/bin/yt-dlp

# Node runtime copied from the pinned official image instead of piping a
# remote install script into bash.
FROM node:26-bookworm-slim AS node-runtime

# Production stage
FROM debian:bookworm-slim

WORKDIR /opt/app

# Install dependencies
RUN apt-get update && apt-get install -y --no-install-recommends \
    python3 python3-pip fontconfig tzdata procps supervisor \
    fonts-noto-core fonts-noto-cjk fonts-noto-extra fonts-inter \
    curl ca-certificates libicu72 libatomic1 libstdc++6 libgcc-s1 \
    && rm -rf /var/lib/apt/lists/* \
    && ln -sf python3 /usr/bin/python

# Install gosu from a pinned release with architecture-specific checksums.
ARG GOSU_VERSION
ARG GOSU_SHA256_X64
ARG GOSU_SHA256_ARM64
RUN set -eux; \
    case "$(uname -m)" in \
      x86_64) GOSU_ASSET="gosu-amd64"; GOSU_SHA256="${GOSU_SHA256_X64}" ;; \
      aarch64) GOSU_ASSET="gosu-arm64"; GOSU_SHA256="${GOSU_SHA256_ARM64}" ;; \
      *) echo "Unsupported architecture: $(uname -m)" >&2; exit 1 ;; \
    esac; \
    curl -fSL "https://github.com/tianon/gosu/releases/download/${GOSU_VERSION}/${GOSU_ASSET}" -o /usr/local/bin/gosu; \
    echo "${GOSU_SHA256}  /usr/local/bin/gosu" | sha256sum -c -; \
    chmod 0755 /usr/local/bin/gosu

# Install Node.js runtime for the frontend.
COPY --from=node-runtime /usr/local/bin/node /usr/local/bin/node
RUN node --version

# Setup user
RUN useradd -u 911 -d /data abc && usermod -a -G users abc

# Install yt-dlp
COPY --from=build-yt-dlp /app/yt-dlp/yt-dlp /usr/local/bin/yt-dlp

# Install ffmpeg/ffprobe (latest static build)
COPY --from=ffmpeg /usr/local/bin/ffmpeg /usr/local/bin/ffmpeg
COPY --from=ffmpeg /usr/local/bin/ffprobe /usr/local/bin/ffprobe

# Setup fonts
RUN chmod 644 /usr/share/fonts/* && chmod -R a+rX /usr/share/fonts

# Copy TwitchDownloaderCLI
COPY --from=tools /tmp/TwitchDownloaderCLI /usr/local/bin/
RUN chmod +x /usr/local/bin/TwitchDownloaderCLI

# Copy api and worker builds
COPY --from=build-api /app/ganymede-api .
COPY --from=build-api /app/ganymede-worker .

# Setup frontend
ENV NODE_ENV=production
ENV NEXT_TELEMETRY_DISABLED=1
RUN addgroup --system --gid 1001 nodejs
RUN adduser --system --uid 1001 nextjs

COPY --from=build-frontend /app/public ./public

RUN mkdir .next
RUN chown nextjs:nodejs .next

COPY --from=build-frontend --chown=nextjs:nodejs /app/.next/standalone ./
COPY --from=build-frontend --chown=nextjs:nodejs /app/.next/static ./.next/static
ENV HOSTNAME="0.0.0.0" 


# Setup entrypoint
COPY entrypoint.sh /usr/local/bin/
RUN chmod +x /usr/local/bin/entrypoint.sh
COPY bin/supervisord-exit-on-fatal.sh /usr/local/bin/supervisord-exit-on-fatal.sh
RUN chmod +x /usr/local/bin/supervisord-exit-on-fatal.sh
COPY supervisord.conf /opt/app/supervisord.conf

EXPOSE 4000
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
