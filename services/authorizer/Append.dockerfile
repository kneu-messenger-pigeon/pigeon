# Appended to build/Dockerfile by build/images.sh: these instructions run as root,
# then the image runs as its user of build/images.
ENV LISTEN=:8080

HEALTHCHECK --start-period=5s --interval=30s --timeout=3s \
  CMD wget --no-verbose --tries=1 --spider http://localhost${LISTEN}/healthcheck || exit 1
