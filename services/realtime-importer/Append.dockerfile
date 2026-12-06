# Appended to build/Dockerfile by build/images.sh. These lines run as root; the image then runs as
# its user in build/images, nobody, which can write /storage: a new volume takes its mode from here.
# The importers keep their state in files in STORAGE_DIR, on the /storage volume.
ENV STORAGE_DIR /storage
RUN mkdir /storage && chmod 777 -R /storage
VOLUME /storage
