# Mock supplier service. Build from the repository root:
#   docker build -f examples/mock-supplier/Dockerfile -t gpuai-oss-mock-supplier .
# Base images are pinned by digest. Dependabot updates the tag and digest together.
FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY examples/mock-supplier ./examples/mock-supplier
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/mock-supplier ./examples/mock-supplier

FROM gcr.io/distroless/static-debian12:latest@sha256:d75cdd72874d4790092fcb1b058493ecf6bb5bf2b2b897045b00ff01d91843f2
COPY --from=build /out/mock-supplier /mock-supplier
EXPOSE 8080
ENTRYPOINT ["/mock-supplier"]
