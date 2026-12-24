FROM alpine:3.22

ARG TARGETARCH
ARG VERSION=dev
ARG REVISION=unknown
ARG CREATED=unknown

LABEL org.opencontainers.image.title="Atrium" \
      org.opencontainers.image.description="Lightweight, self-hosted learning management system" \
      org.opencontainers.image.licenses="AGPL-3.0-only" \
      org.opencontainers.image.source="https://github.com/greenjava/atrium" \
      org.opencontainers.image.url="https://github.com/greenjava/atrium" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${REVISION}" \
      org.opencontainers.image.created="${CREATED}"

COPY --chown=65534:65534 ${TARGETARCH}/atrium /usr/local/bin/atrium
COPY --chown=65534:65534 data/ /data/

WORKDIR /data
USER 65534:65534
EXPOSE 8080
VOLUME ["/data"]

ENTRYPOINT ["/usr/local/bin/atrium"]
CMD ["serve"]
