FROM node:24-bookworm-slim@sha256:57701ab7c5e907b8a28c043c4ae5dad66156fc2016bc05602f07d688cf2c0202 AS frontend
WORKDIR /src/web
COPY web/package*.json ./
RUN npm ci --no-fund --no-audit
COPY web/ ./
RUN npm run build

FROM golang:1.27-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS backend
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd/ cmd/
COPY internal/ internal/
COPY sdk/v1/ sdk/v1/
COPY db/migrations/ db/migrations/
COPY web/embed.go web/
COPY web/theme/ web/theme/
COPY --from=frontend /src/web/dist web/dist
ARG DS_VERSION=dev
ARG DS_COMMIT=unknown
ARG DS_BUILD_TIME=unknown
ARG DS_RELEASE_PUBKEY
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags "-s -w -X ds-panel/internal/buildinfo.Version=${DS_VERSION} -X ds-panel/internal/buildinfo.Commit=${DS_COMMIT} -X ds-panel/internal/buildinfo.BuildTime=${DS_BUILD_TIME}${DS_RELEASE_PUBKEY:+ -X ds-panel/internal/buildinfo.ReleasePublicKey=${DS_RELEASE_PUBKEY}}" \
    -o /out/ds-panel ./cmd/ds-panel && \
    mkdir -p /out/licenses && cp /usr/local/go/LICENSE /out/licenses/go && \
    cp "$(go list -m -f '{{.Dir}}' github.com/lib/pq)/LICENSE" /out/licenses/pq && \
    cp "$(go list -m -f '{{.Dir}}' golang.org/x/crypto)/LICENSE" /out/licenses/x-crypto && \
    cp "$(go list -m -f '{{.Dir}}' golang.org/x/sys)/LICENSE" /out/licenses/x-sys

FROM debian:bookworm-slim@sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c
COPY --from=backend /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=backend /out/ds-panel /usr/local/bin/
COPY --from=backend /out/licenses/ /usr/share/doc/ds-panel/
COPY LICENSE /usr/share/doc/ds-panel/LICENSE
COPY --chmod=755 deploy/prepare.sh /usr/local/bin/ds-prepare
RUN install -d -m 0700 -o 999 -g 999 /srv/data /srv/keys /srv/db-admin /srv/db-auth
USER 999:999
WORKDIR /srv
ENTRYPOINT ["ds-panel"]
CMD ["serve"]
