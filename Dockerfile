# syntax=docker/dockerfile:1

FROM node:26.14.0-slim AS assets
WORKDIR /app
RUN --mount=type=cache,target=/root/.npm npm install --global npm@12.2.3
COPY package.json package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY vite.config.ts tsconfig.json ./
COPY resources ./resources
COPY public ./public
RUN npm run build

FROM rust:1.100.1-slim-trixie AS binary
WORKDIR /app
ARG CARGO_PROFILE_RELEASE_LTO=off
ARG CARGO_PROFILE_RELEASE_CODEGEN_UNITS=2
ARG CARGO_PROFILE_RELEASE_OPT_LEVEL=s
ARG CARGO_BUILD_JOBS=1
ENV CARGO_INCREMENTAL=0 \
    CARGO_BUILD_BUILD_DIR=/app/target \
    CARGO_TERM_COLOR=never \
    CARGO_PROFILE_RELEASE_DEBUG=0 \
    CARGO_PROFILE_RELEASE_PANIC=abort \
    RUSTFLAGS="-C link-arg=-Wl,--no-keep-memory -C link-arg=-Wl,--reduce-memory-overheads"
COPY Cargo.toml Cargo.lock build.rs ./
COPY .cargo ./.cargo
COPY src ./src
COPY resources/fonts ./resources/fonts
COPY database ./database
RUN --mount=type=cache,target=/usr/local/cargo/registry \
    --mount=type=cache,target=/app/target \
    cargo build --release --locked --bin crm \
    && cp target/release/crm /usr/local/bin/crm \
    && mkdir -p /out/storage/app /out/storage/logs

FROM gcr.io/distroless/cc-debian13:nonroot AS runtime
WORKDIR /app
COPY --from=binary /usr/local/bin/crm /app/crm
COPY --from=binary --chown=65532:65532 /out/storage /app/storage
COPY --from=assets /app/public ./public
COPY resources/views ./resources/views
ENV APP_ENV=production \
    APP_DEBUG=false \
    SERVER_HOST=0.0.0.0 \
    SERVER_PORT=8000 \
    LOG_CHANNEL=stderr \
    LOG_FORMAT=json
EXPOSE 8000
HEALTHCHECK --interval=15s --timeout=5s --start-period=10s --retries=3 CMD ["/app/crm", "health"]
ENTRYPOINT ["/app/crm"]
