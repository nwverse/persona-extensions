package ext

import (
	"context"
	"encoding/base64"
	"errors"

	"github.com/nwverse/persona/sdk/go/wire"
)

// Installation-owned business storage (docs/extensions/extensions.md "Installation-owned business storage",
// schema/extension/storage.schema.json): default-deny logical keys, atomic transactions, bounded queues and blobs.
// These methods grant no authority on their own: the manager checks every key, queue and blob against the actual
// grant and binds the process attempt on stdio. Calls forward verbatim without automatic retries; keep the request
// ID and payload when a mutation's outcome is unknown.

const (
	// StorageBytesMost is the maximum decoded byte length of one storage value or blob chunk (64 KiB).
	StorageBytesMost = 64 << 10
	// StorageEncodedMost is the maximum canonical base64 length of StorageBytesMost bytes.
	StorageEncodedMost = 87384
)

// StorageBytes encodes bounded business bytes as canonical standard base64 for storage values and blob chunks.
// Values and chunks are at most StorageBytesMost (64 KiB) decoded.
func StorageBytes(data []byte) (string, error) {
	if len(data) > StorageBytesMost {
		return "", errors.New("ext: storage values and chunks are at most 64 KiB")
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

// StorageValue decodes a canonical standard base64 storage value or blob chunk of at most StorageBytesMost (64 KiB).
func StorageValue(encoded string) ([]byte, error) {
	if len(encoded) > StorageEncodedMost {
		return nil, errors.New("ext: storage value exceeds the encoded bound")
	}
	data, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || base64.StdEncoding.EncodeToString(data) != encoded {
		return nil, errors.New("ext: noncanonical storage base64")
	}
	if len(data) > StorageBytesMost {
		return nil, errors.New("ext: storage values and chunks are at most 64 KiB")
	}
	return data, nil
}

// StorageRevision returns a pointer to rev for wire.StorageOperation.Revision: empty string requires absence, a
// non-empty string checks that exact CAS revision, and nil is unconditional.
func StorageRevision(rev string) *string { return &rev }

// StorageRequest obtains an opaque timestamped mutation ID from the host (expires after five minutes).
// Keep the same ID and payload when recovering an unknown outcome; this client never retries automatically.
func (h *Hub) StorageRequest(ctx context.Context) (wire.StorageRequestResult, error) {
	return callHub[wire.StorageRequestResult](ctx, h, "storage.request", wire.StorageEmptyParams{})
}

// StorageGet reads one declared storage entry.
func (h *Hub) StorageGet(ctx context.Context, key string) (wire.StorageEntry, error) {
	return callHub[wire.StorageEntry](ctx, h, "storage.get", wire.StorageKeyParams{Key: key})
}

// StorageList reads bounded key/revision metadata filtered to currently granted keys.
func (h *Hub) StorageList(ctx context.Context, p wire.StorageListParams) (wire.StorageListResult, error) {
	return callHub[wire.StorageListResult](ctx, h, "storage.list", p)
}

// StorageTransaction atomically executes up to 32 check, put, delete, enqueue or ack operations.
func (h *Hub) StorageTransaction(ctx context.Context, p wire.StorageTransactionParams) (wire.StorageTransactionResult, error) {
	return callHub[wire.StorageTransactionResult](ctx, h, "storage.transaction", p)
}

// StorageQueueList reads a cursor-addressable page of jobs for a declared queue key.
func (h *Hub) StorageQueueList(ctx context.Context, p wire.StorageQueueListParams) (wire.StorageQueueListResult, error) {
	return callHub[wire.StorageQueueListResult](ctx, h, "storage.queue.list", p)
}

// StorageQueueEnqueue enqueues a job deduplicated by its declared queue key and deduplication identity.
func (h *Hub) StorageQueueEnqueue(ctx context.Context, p wire.StorageEnqueueParams) (wire.StorageJobResult, error) {
	return callHub[wire.StorageJobResult](ctx, h, "storage.queue.enqueue", p)
}

// StorageQueueClaim claims one due pending job with a host-run-bound lease.
func (h *Hub) StorageQueueClaim(ctx context.Context, p wire.StorageClaimParams) (wire.StorageClaimResult, error) {
	return callHub[wire.StorageClaimResult](ctx, h, "storage.queue.claim", p)
}

// StorageQueueRenew extends the current run's unexpired lease on the given key, job and lease token.
func (h *Hub) StorageQueueRenew(ctx context.Context, p wire.StorageRenewParams) (wire.StorageJobResult, error) {
	return callHub[wire.StorageJobResult](ctx, h, "storage.queue.renew", p)
}

// StorageQueueAck marks a currently leased job completed under its active lease token.
func (h *Hub) StorageQueueAck(ctx context.Context, p wire.StorageSettleParams) (wire.StorageJobResult, error) {
	return callHub[wire.StorageJobResult](ctx, h, "storage.queue.ack", p)
}

// StorageQueueForget removes a completed job.
func (h *Hub) StorageQueueForget(ctx context.Context, p wire.StorageSettleParams) (wire.StorageDeleteResult, error) {
	return callHub[wire.StorageDeleteResult](ctx, h, "storage.queue.forget", p)
}

// StorageQueueRetry returns a currently leased job to pending under the same job ID and future deadline.
func (h *Hub) StorageQueueRetry(ctx context.Context, p wire.StorageRetryParams) (wire.StorageJobResult, error) {
	return callHub[wire.StorageJobResult](ctx, h, "storage.queue.retry", p)
}

// StorageBlobCreate allocates an opaque blob handle under a declared key.
func (h *Hub) StorageBlobCreate(ctx context.Context, p wire.StorageBlobCreateParams) (wire.StorageBlobCreateResult, error) {
	return callHub[wire.StorageBlobCreateResult](ctx, h, "storage.blob.create", p)
}

// StorageBlobWrite appends a bounded canonical base64 chunk at the exact committed offset.
func (h *Hub) StorageBlobWrite(ctx context.Context, p wire.StorageBlobWriteParams) (wire.StorageBlobWriteResult, error) {
	return callHub[wire.StorageBlobWriteResult](ctx, h, "storage.blob.write", p)
}

// StorageBlobFinish seals a blob so it can be read.
func (h *Hub) StorageBlobFinish(ctx context.Context, p wire.StorageBlobMutateParams) (wire.StorageBlobFinishResult, error) {
	return callHub[wire.StorageBlobFinishResult](ctx, h, "storage.blob.finish", p)
}

// StorageBlobRead reads a bounded offset range from a sealed blob.
func (h *Hub) StorageBlobRead(ctx context.Context, p wire.StorageBlobReadParams) (wire.StorageBlobReadResult, error) {
	return callHub[wire.StorageBlobReadResult](ctx, h, "storage.blob.read", p)
}

// StorageBlobDelete deletes a blob handle.
func (h *Hub) StorageBlobDelete(ctx context.Context, p wire.StorageBlobMutateParams) (wire.StorageDeleteResult, error) {
	return callHub[wire.StorageDeleteResult](ctx, h, "storage.blob.delete", p)
}
