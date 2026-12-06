FROM jacobalberty/firebird:v5.0

# Since jacobalberty/firebird v5 the default firebird.conf no longer has
# "DatabaseAccess = Restrict /firebird/data", so relative database names
# (dekanat.fdb in make-db, the healthcheck and the clients' DSN) do not resolve
# into /firebird/data anymore. RestrictAccess=true makes the entrypoint set it back.
ENV RestrictAccess=true

COPY make-db /workspace/make-db
COPY schema /workspace/schema

# make-db starts Firebird on port 3050 and waits for that port. --network=none gives it a
# network namespace of its own: otherwise BuildKit runs this step for all the platforms of a
# build (release.yaml builds linux/amd64 and linux/arm64 at once) in one network namespace,
# so the make-db of one platform would see the Firebird of the other and go on too early.
RUN --network=none /workspace/make-db
RUN rm -rf /workspace

ENV ISC_PASSWORD test
COPY docker-healthcheck.conf /firebird/etc/docker-healthcheck.conf
