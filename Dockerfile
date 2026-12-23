# The build context holds only the static worker and, for the bundled task, a renderer.
ARG BASE=scratch
FROM ${BASE}
COPY --chmod=0555 worker render /
USER 65532:65532
ENTRYPOINT ["/worker"]
