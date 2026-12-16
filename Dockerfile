FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:d200d2dd76b03a99b52651fd1325aff7dcd35422c35c01bac56571b0507f3deb AS builder

ARG TARGETOS
ARG TARGETARCH

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -o aws-cost-exporter .

# ---- runtime ----
FROM ghcr.io/cujarrett/base-distroless:static-debian13@sha256:c52b2c96eef4b2fd1ab5b17656094fb9302fb3f72a56ff21c8c4cb29c424f8b0

WORKDIR /app

COPY --from=builder /app/aws-cost-exporter .

EXPOSE 8080

ENTRYPOINT ["./aws-cost-exporter"]
