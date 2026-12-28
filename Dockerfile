FROM alpine:3.25.1 AS certificates

FROM scratch

COPY --from=certificates /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
# Built by the workflow, which reuses the packages its checks compiled.
COPY today /
COPY LICENSE /
USER 568:568
EXPOSE 8080
ENTRYPOINT ["/today"]
