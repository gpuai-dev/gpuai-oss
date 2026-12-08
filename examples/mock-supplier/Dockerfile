# Mock supplier service. Build from the repository root:
#   docker build -f examples/mock-supplier/Dockerfile -t gpuai-oss-mock-supplier .
# Base images are pinned by digest. Dependabot updates the tag and digest together.
FROM golang:1.27.4-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY examples/mock-supplier ./examples/mock-supplier
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/mock-supplier ./examples/mock-supplier

FROM gcr.io/distroless/static-debian12:latest@sha256:d75cdd72874d4790092fcb1b058493ecf6bb5bf2b2b897045b00ff01d91843f2
COPY --from=build /out/mock-supplier /mock-supplier
EXPOSE 8080
ENTRYPOINT ["/mock-supplier"]
