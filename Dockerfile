FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS build
WORKDIR /src
COPY custom-harness/go.mod custom-harness/go.sum ./
RUN go mod download
COPY custom-harness/cmd ./cmd
COPY custom-harness/internal ./internal
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -mod=readonly -trimpath -o /harness ./cmd/harness

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /harness /harness
USER 65532:65532
EXPOSE 8081
ENTRYPOINT ["/harness"]
CMD ["-listen", "0.0.0.0:8081"]
