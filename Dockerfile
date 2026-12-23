FROM scratch
COPY --chmod=0555 worker /worker
USER 65532:65532
ENTRYPOINT ["/worker"]
