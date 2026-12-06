# Appended to build/Dockerfile by build/images.sh: these instructions run as root,
# then the image runs as its user of build/images.
RUN mkdir /workdir && chmod 777 -R /workdir
WORKDIR /workdir
