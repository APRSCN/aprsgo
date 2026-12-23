# Use the staged release directory as the build context. No target code runs
# during assembly. Only the builder needs a distribution image for its CA bundle.
FROM --platform=$BUILDPLATFORM alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2 AS trust

FROM scratch
ARG VERSION
ARG TARGETARCH
COPY --from=trust /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --chmod=0555 assets/aprsgo-${VERSION}-linux-${TARGETARCH} /usr/local/bin/aprsgo
COPY assets/LICENSE* /usr/share/doc/aprsgo/
COPY docker.yaml /etc/aprsgo/config.yaml
ENV APRSGO_CONFIG=/etc/aprsgo/config.yaml
WORKDIR /var/lib/aprsgo
USER 65532:65532
EXPOSE 14580/tcp 14501/tcp
ENTRYPOINT ["/usr/local/bin/aprsgo"]
