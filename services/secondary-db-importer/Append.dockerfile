# Appended to build/Dockerfile by build/images.sh. These lines run as root; the image then runs as
# its user in build/images, nobody, which can write /storage: a new volume takes its mode from here.
# The watcher keeps the last state of the secondary Dekanat DB in STORAGE_FILE, on the /storage volume.
ENV STORAGE_FILE /storage/storage.json
RUN mkdir /storage && touch /storage/storage.json && chmod 777 -R /storage
VOLUME /storage
