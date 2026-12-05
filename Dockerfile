# syntax=docker/dockerfile:1.7

FROM node:26-slim AS assets
WORKDIR /app
RUN --mount=type=cache,target=/root/.npm npm install --global npm@12.2.3
COPY package.json package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY vite.config.ts tsconfig.json ./
COPY resources ./resources
COPY public ./public
RUN npm run build

FROM golang:1.27-trixie AS binary
WORKDIR /app
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -buildvcs=false -tags timetzdata -ldflags="-s -w" -o /out/app/crm . \
    && mkdir -p /out/app/storage/app /out/app/storage/logs /out/app/storage/framework \
    && mkdir -p -m 1777 /out/tmp \
    && mkdir -p /out/etc/ssl/certs \
    && cp /etc/ssl/certs/ca-certificates.crt /out/etc/ssl/certs/ \
    && cp /etc/mime.types /out/etc/ \
    && chown -R 65532:65532 /out/app/storage

FROM scratch AS runtime
COPY --from=binary /out/ /
COPY --from=assets /app/public /app/public
WORKDIR /app
USER 65532:65532
ENV APP_ENV=production \
    APP_DEBUG=false \
    SERVER_HOST=0.0.0.0 \
    SERVER_PORT=8000 \
    LOG_CHANNEL=stderr \
    LOG_FORMAT=json
EXPOSE 8000
HEALTHCHECK --interval=15s --timeout=5s --start-period=10s --retries=3 CMD ["/app/crm", "health"]
ENTRYPOINT ["/app/crm"]
