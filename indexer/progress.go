package indexer

// IndexProgressKind identifies the kind of indexing progress event.
type IndexProgressKind int

const (
	// ProgressScan reports progress while scanning and filtering file metadata.
	// Current/Total count scanned files; Path is the file currently inspected.
	// Unchanged files and pre-selection filter skips do not emit outcome events.
	ProgressScan IndexProgressKind = iota

	// ProgressFileSelected fires after filtering confirms a file requires indexing.
	// Current is 1-indexed selection order; Total is the number of selected files.
	ProgressFileSelected

	// ProgressEmbedding reports aggregate embedding progress.
	// Batches may mix chunks from several files, so this is not per-file.
	// On sequential (non-batch) embedders, Current/Total are file counts.
	ProgressEmbedding

	// ProgressFileCompleted fires only after chunks and document metadata are stored.
	// ChunkCount may be zero for files that produce no embeddable chunks.
	ProgressFileCompleted

	// ProgressFileFailed is a post-selection terminal outcome when indexing fails for a file.
	ProgressFileFailed

	// ProgressFileRemoved fires when an orphaned index entry is removed.
	ProgressFileRemoved

	// ProgressIndexFinished fires once at the end of a full index run with final stats.
	ProgressIndexFinished
)

// IndexProgressEvent is a unified progress event for full-index runs.
// Only fields applicable to Kind are meaningful; others are zero values.
type IndexProgressEvent struct {
	Kind IndexProgressKind

	// Path is set for file-scoped events (selected, completed, failed, removed, scan).
	Path string

	// Current/Total are used for scan and selection counters.
	Current int
	Total   int

	// ChunkCount is set on FileCompleted.
	ChunkCount int

	// Reason is set on FileFailed to classify the failure.
	Reason string

	// Err is set on FileFailed.
	Err error

	// Embedding / retry fields (ProgressEmbedding).
	BatchIndex      int
	TotalBatches    int
	CompletedChunks int
	TotalChunks     int
	Retrying        bool
	Attempt         int
	StatusCode      int

	// Stats is set on ProgressIndexFinished.
	Stats *IndexStats
}

// IndexProgressCallback receives indexing lifecycle events.
// Callers must tolerate concurrent delivery from embed worker goroutines.
type IndexProgressCallback func(event IndexProgressEvent)

// adaptProgressCallbacks maps unified events onto the legacy dual-callback API.
// Scan events drive ProgressCallback; embedding events drive BatchProgressCallback.
func adaptProgressCallbacks(onProgress ProgressCallback, onBatchProgress BatchProgressCallback) IndexProgressCallback {
	if onProgress == nil && onBatchProgress == nil {
		return nil
	}

	return func(event IndexProgressEvent) {
		switch event.Kind {
		case ProgressScan:
			if onProgress != nil {
				onProgress(ProgressInfo{
					Current:     event.Current,
					Total:       event.Total,
					CurrentFile: event.Path,
				})
			}
		case ProgressEmbedding:
			if onBatchProgress != nil {
				onBatchProgress(BatchProgressInfo{
					BatchIndex:      event.BatchIndex,
					TotalBatches:    event.TotalBatches,
					CompletedChunks: event.CompletedChunks,
					TotalChunks:     event.TotalChunks,
					Retrying:        event.Retrying,
					Attempt:         event.Attempt,
					StatusCode:      event.StatusCode,
				})
			}
		}
	}
}

// wrapEventBatchProgress creates an embedder.BatchProgress callback that emits ProgressEmbedding events.
func wrapEventBatchProgress(onEvent IndexProgressCallback) func(batchIndex, totalBatches, completedChunks, totalChunks int, retrying bool, attempt int, statusCode int) {
	if onEvent == nil {
		return nil
	}
	return func(batchIndex, totalBatches, completedChunks, totalChunks int, retrying bool, attempt int, statusCode int) {
		onEvent(IndexProgressEvent{
			Kind:            ProgressEmbedding,
			BatchIndex:      batchIndex,
			TotalBatches:    totalBatches,
			CompletedChunks: completedChunks,
			TotalChunks:     totalChunks,
			Retrying:        retrying,
			Attempt:         attempt,
			StatusCode:      statusCode,
		})
	}
}

func emitProgress(onEvent IndexProgressCallback, event IndexProgressEvent) {
	if onEvent != nil {
		onEvent(event)
	}
}
