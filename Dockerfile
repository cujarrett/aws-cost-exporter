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
FROM ghcr.io/cujarrett/base-distroless:static-debian13@sha256:a8900525705863015823b54dc37e3ae497cc7bcd4025944c1758ec46dd74f77c

WORKDIR /app

COPY --from=builder /app/aws-cost-exporter .

EXPOSE 8080

ENTRYPOINT ["./aws-cost-exporter"]
