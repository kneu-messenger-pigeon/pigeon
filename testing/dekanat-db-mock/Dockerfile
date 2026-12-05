FROM --platform=${BUILDPLATFORM:-linux/amd64} jacobalberty/firebird:v5.0

# Since jacobalberty/firebird v5 the default firebird.conf no longer has
# "DatabaseAccess = Restrict /firebird/data", so relative database names
# (dekanat.fdb in make-db, the healthcheck and the clients' DSN) do not resolve
# into /firebird/data anymore. RestrictAccess=true makes the entrypoint set it back.
ENV RestrictAccess=true

COPY make-db /workspace/make-db
COPY schema /workspace/schema

RUN /workspace/make-db
RUN rm -rf /workspace

ENV ISC_PASSWORD test
COPY docker-healthcheck.conf /firebird/etc/docker-healthcheck.conf
