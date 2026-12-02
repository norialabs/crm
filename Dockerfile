# syntax=docker/dockerfile:1.7

FROM node:24-slim AS assets
WORKDIR /app
COPY package.json package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY vite.config.ts tsconfig.json ./
COPY resources ./resources
COPY public ./public
RUN npm run build

FROM rust:1.100-slim-trixie AS binary
WORKDIR /app
ENV CARGO_INCREMENTAL=0 \
    CARGO_BUILD_BUILD_DIR=/app/target \
    CARGO_TERM_COLOR=never
COPY Cargo.toml Cargo.lock build.rs ./
COPY .cargo ./.cargo
COPY src ./src
COPY database ./database
RUN --mount=type=cache,target=/usr/local/cargo/registry \
    --mount=type=cache,target=/app/target \
    cargo build --release --locked \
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
