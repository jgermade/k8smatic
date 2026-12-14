# The k8smatic image for in-cluster mode. It packages the release binaries
# built by `make dist` (see .github/workflows/release.yml); nothing is
# compiled here.
FROM gcr.io/distroless/static-debian12:nonroot
ARG TARGETARCH
ARG TARGETVARIANT
COPY dist/k8smatic-linux-${TARGETARCH}${TARGETVARIANT} /k8smatic
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/k8smatic"]
CMD ["serve"]
