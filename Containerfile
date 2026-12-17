# The container image of praxium (docs/guides/install-on-kubernetes.md, ADR-0136).
#
# It builds with no network: the base is scratch, and everything it holds comes from the build context, which
# scripts/build-image.sh fills from a release archive made by scripts/release-build.sh (the program, which has the web UI
# inside, and the license files). The image has nothing else: no shell, no tools, no CA certificates, no time zone
# data and no user database. So:
#   - it runs as a number (65532), which a cluster can check with runAsNonRoot;
#   - it writes only to the volumes that are mounted into it: the data folder, a memory volume for the master key, and a volume for
#     temporary files at /tmp, where a run of a source with a join refinement sorts its rows (a server started with -source-ingestion
#     will not start without one);
#   - a CA that is not public is mounted as a file and named by SSL_CERT_FILE, and never put in the image;
#   - the secrets of an install are never in the image: the cluster mounts them.
FROM scratch

ARG VERSION=0.0.0

LABEL org.opencontainers.image.title="praxium" \
      org.opencontainers.image.description="Praxium turns the data of your IT infrastructure into a knowledge graph" \
      org.opencontainers.image.source="https://github.com/ysk6506/praxium" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.version="${VERSION}"

COPY praxium /usr/local/bin/praxium
COPY LICENSE NOTICE THIRD_PARTY_NOTICES.md /licenses/

ENV PATH=/usr/local/bin
USER 65532:65532
EXPOSE 8443
ENTRYPOINT ["/usr/local/bin/praxium"]
