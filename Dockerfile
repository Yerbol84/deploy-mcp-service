# IQDeployMCP — один бинарник, минимальный runtime (IQD-STK-014).
# multi-stage, статическая сборка, непривилегированный пользователь, read-only ФС.
FROM golang:1.26-alpine AS build
ARG VERSION=0.2.0
WORKDIR /src
ARG GOPROXY=https://goproxy.io,direct https://proxy.golang.org,direct
ENV GOPROXY=${GOPROXY}
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.buildVersion=${VERSION}" -o /out/iqd ./cmd/iqd

FROM alpine:3.21
RUN addgroup -g 10001 iqd && adduser -D -u 10001 -G iqd -h /var/lib/iqd iqd \
 && apk add --no-cache ca-certificates tzdata \
 && mkdir -p /var/lib/iqd /run/iqd \
 && chown -R iqd:iqd /var/lib/iqd /run/iqd
COPY --from=build /out/iqd /usr/local/bin/iqd
USER 10001:10001
ENV IQD_DATA_DIR=/var/lib/iqd
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["/usr/local/bin/iqd"]
CMD ["serve", "--addr", "0.0.0.0:8080"]
