package events

import "github.com/segmentio/kafka-go"

// WriterCompression is the compression of the batches that every producer writes.
// The consumers need no setting: kafka-go decompresses each batch by the codec that the batch names,
// so the batches written before, uncompressed, stay readable.
// zstd makes the JSON of a batch of 100 score events about ten times smaller, for ~0.2 µs per event.
const WriterCompression = kafka.Zstd
