FROM node:24-bookworm-slim AS web
WORKDIR /src
COPY package.json package-lock.json ./
RUN npm ci --ignore-scripts --no-audit --no-fund --registry=https://registry.npmmirror.com || npm ci --ignore-scripts --no-audit --no-fund --registry=https://registry.npmjs.org --replace-registry-host=always
COPY web ./web
RUN npm run build

FROM golang:1.27-bookworm AS build
ENV CGO_ENABLED=0 GOPROXY=https://goproxy.cn|https://proxy.golang.org|direct
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY --from=web /src/dist ./dist
COPY web/index.html web/style.css ./web/
RUN go test ./... && go build -trimpath -ldflags="-s -w" -o /stockwatch .

FROM alpine:3.22
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
RUN mkdir /data && chown 10001:10001 /data
COPY --from=build /stockwatch /stockwatch
USER 10001:10001
ENV LISTEN=:8790 DB_PATH=/data/stockwatch.db
EXPOSE 8790
ENTRYPOINT ["/stockwatch"]
