FROM scratch
COPY herdr-recall-server /herdr-recall-server
USER 65532:65532
ENV HOME=/data
EXPOSE 8788
ENTRYPOINT ["/herdr-recall-server", "--db", "/data/server.db"]
HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=3 CMD ["/herdr-recall-server", "--check"]
