# Workload image for the Kubernetes variants.
#   docker build -t gthulhu-bench-workloads:local docs/blog/kits/common
FROM gcc:14-bookworm AS build
COPY Makefile /w/
COPY src /w/src
RUN make -C /w

FROM debian:12-slim
COPY --from=build /w/bin/ /usr/local/bin/
