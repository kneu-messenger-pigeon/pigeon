# Appended to build/Dockerfile by build/images.sh, which then drops its USER line: the image runs as root.
# The watcher keeps the last state of the secondary Dekanat DB in STORAGE_FILE, on the /storage volume.
ENV STORAGE_FILE /storage/storage.json
VOLUME /storage
RUN mkdir /storage && touch /storage/storage.json && chmod 777 -R /storage
