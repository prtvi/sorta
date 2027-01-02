package models

import "os"

// Bucket is a physical photo location under the working directory.
type Bucket string

const (
	BucketRoot        Bucket = "root"
	BucketLiked       Bucket = "liked"
	BucketShortlisted Bucket = "shortlisted"
	BucketPosting     Bucket = "posting"
	BucketSharing     Bucket = "sharing"
	BucketDisliked    Bucket = "disliked"
	BucketPosted      Bucket = "posted" // archive of already-posted finals; Finder-managed
)

// Valid reports whether b is a known bucket.
func (b Bucket) Valid() bool {
	switch b {
	case BucketRoot, BucketLiked, BucketShortlisted, BucketPosting, BucketSharing, BucketDisliked, BucketPosted:
		return true
	default:
		return false
	}
}

// LibraryBucket reports whether b can appear in the Library sidebar.
// Includes root (Unclassified) so burst groups can be browsed before culling.
func (b Bucket) LibraryBucket() bool {
	return b.Valid()
}

// Movable reports whether photos may be moved into or out of this bucket via Sorta.
// Posted is Finder-managed only — no in/out classification moves.
func (b Bucket) Movable() bool {
	return b.Valid() && b != BucketPosted
}

type MediaKind string

const (
	PhotoKind MediaKind = "photo"
	VideoKind MediaKind = "video"
)

// VideoDetails is populated incrementally. Discovery only requires file size.
type VideoDetails struct {
	SizeBytes     *int64  `json:"size_bytes,omitempty"`
	DurationMS    *int64  `json:"duration_ms,omitempty"`
	Width         int     `json:"width,omitempty"`
	Height        int     `json:"height,omitempty"`
	Rotation      *int    `json:"rotation,omitempty"`
	FrameRate     float64 `json:"frame_rate,omitempty"`
	VideoCodec    string  `json:"video_codec,omitempty"`
	AudioCodec    string  `json:"audio_codec,omitempty"`
	Bitrate       int64   `json:"bitrate,omitempty"`
	AudioChannels int     `json:"audio_channels,omitempty"`
}

// Photo retains the legacy listing name for both kinds of media.
type Photo struct {
	ModifiedAt string        `json:"modified_at,omitempty"`
	Revision   string        `json:"revision,omitempty"`
	Kind       MediaKind     `json:"kind"`
	Video      *VideoDetails `json:"video,omitempty"`

	Camera     string `json:"camera,omitempty"`
	Name       string `json:"name"`
	URL        string `json:"url"`
	BurstID    string `json:"burst_id,omitempty"`
	BurstIndex int    `json:"burst_index"`
	BurstSize  int    `json:"burst_size,omitempty"`
	TakenAt    string `json:"taken_at,omitempty"`
}

// PhotoAction is a classification destination (subset of buckets).
type PhotoAction string

const (
	ActionLiked       PhotoAction = "liked"
	ActionShortlisted PhotoAction = "shortlisted"
	ActionPosting     PhotoAction = "posting"
	ActionDisliked    PhotoAction = "disliked"
	ActionSharing     PhotoAction = "sharing"
)

// Valid reports whether a is a known action.
func (a PhotoAction) Valid() bool {
	switch a {
	case ActionLiked, ActionShortlisted, ActionPosting, ActionDisliked, ActionSharing:
		return true
	default:
		return false
	}
}

// ToBucket maps a cull action to a bucket.
func (a PhotoAction) ToBucket() Bucket {
	return Bucket(a)
}

// ActionRequest is the body for POST /api/photos/:filename/action.
type ActionRequest struct {
	Action PhotoAction `json:"action"`
}

// BurstKeepRequest keeps one frame and classifies the rest of its burst.
type BurstKeepRequest struct {
	KeepAction PhotoAction `json:"keep_action"`
	RestAction PhotoAction `json:"rest_action"`
	From       Bucket      `json:"from"`
}

// BurstKeepResponse is returned after a burst keep operation.
type BurstKeepResponse struct {
	Success bool     `json:"success"`
	Kept    string   `json:"kept"`
	Moved   []string `json:"moved"`
	Stats   *Stats   `json:"stats,omitempty"`
}

// CompanionMove records a sidecar file moved with a photo (e.g. Sony .ARW).
type CompanionMove struct {
	Identity     os.FileInfo `json:"-"`
	OriginalPath string
	Destination  string
}

// ActionRecord stores enough information to undo a move.
type ActionRecord struct {
	Identity     os.FileInfo `json:"-"`
	Filename     string
	OriginalPath string
	Destination  string
	Action       PhotoAction
	FromBucket   Bucket
	ToBucket     Bucket
	Companions   []CompanionMove
}

// UndoEntry is one undo step; may contain multiple records for a bulk move.
type UndoEntry struct {
	Records []ActionRecord
}

// PhotosResponse is the GET /api/photos payload.
type PhotosResponse struct {
	Photos []Photo `json:"photos"`
	Stats  Stats   `json:"stats"`
}

// LibraryResponse is GET /api/library/:bucket.
type LibraryResponse struct {
	Bucket       Bucket       `json:"bucket"`
	Photos       []Photo      `json:"photos"`
	Bursts       []BurstGroup `json:"bursts"`
	Singles      []Photo      `json:"singles"`
	Stats        *Stats       `json:"stats,omitempty"`
	DirSizeBytes int64        `json:"dir_size_bytes"`
}

// BurstGroup is a cluster of photos detected by capture time.
type BurstGroup struct {
	ID     string  `json:"id"`
	Size   int     `json:"size"`
	Photos []Photo `json:"photos"`
}

// Stats reflects filesystem classification counts.
type Stats struct {
	Total            int   `json:"total"`
	Remaining        int   `json:"remaining"` // unclassified (root); kept for Cull UI
	Root             int   `json:"root"`
	Liked            int   `json:"liked"`
	Shortlisted      int   `json:"shortlisted"`
	Posting          int   `json:"posting"`
	Sharing          int   `json:"sharing"`
	Disliked         int   `json:"disliked"`
	Posted           int   `json:"posted"`
	RootDirSizeBytes int64 `json:"root_dir_size_bytes"`
}

// SessionStats tracks actions in the current process only.
type SessionStats struct {
	Reviewed           int     `json:"reviewed"`
	Liked              int     `json:"liked"`
	Shortlisted        int     `json:"shortlisted"`
	Disliked           int     `json:"disliked"`
	Sharing            int     `json:"sharing"`
	AvgDecisionSeconds float64 `json:"avg_decision_seconds"`
}

// StatsResponse combines filesystem and session stats.
type StatsResponse struct {
	Filesystem Stats        `json:"filesystem"`
	Session    SessionStats `json:"session"`
}

// ActionResponse is returned after a successful classification.
type ActionResponse struct {
	Destination string      `json:"destination,omitempty"`
	Success     bool        `json:"success"`
	Photo       string      `json:"photo"`
	Action      PhotoAction `json:"action"`
	Stats       *Stats      `json:"stats,omitempty"`
}

// MoveRequest is POST /api/photos/move.
type MoveRequest struct {
	Filename string `json:"filename"`
	From     Bucket `json:"from"`
	To       Bucket `json:"to"`
}

// MoveResponse is a single move result.
type MoveResponse struct {
	Destination string `json:"destination,omitempty"`
	Success     bool   `json:"success"`
	Filename    string `json:"filename"`
	From        Bucket `json:"from,omitempty"`
	To          Bucket `json:"to,omitempty"`
	Stats       *Stats `json:"stats,omitempty"`
}

// BulkMoveItem is one photo in a bulk move.
type BulkMoveItem struct {
	Revision string `json:"revision,omitempty"`
	Filename string `json:"filename"`
	From     Bucket `json:"from"`
}

// BulkMoveRequest is POST /api/photos/move-bulk.
type BulkMoveRequest struct {
	Photos []BulkMoveItem `json:"photos"`
	To     Bucket         `json:"to"`
}

// BulkMoveItemResult is per-file outcome.
type BulkMoveItemResult struct {
	Destination string `json:"destination,omitempty"`
	Filename    string `json:"filename"`
	Success     bool   `json:"success"`
	Error       string `json:"error,omitempty"`
}

// BulkMoveResponse summarizes a bulk move.
type BulkMoveResponse struct {
	Success     bool                 `json:"success"`
	MovedCount  int                  `json:"movedCount"`
	FailedCount int                  `json:"failedCount"`
	Results     []BulkMoveItemResult `json:"results"`
	Stats       *Stats               `json:"stats,omitempty"`
}

// ResetUnclassifiedResponse is POST /api/photos/reset-unclassified.
type ResetUnclassifiedResponse struct {
	Success     bool   `json:"success"`
	MovedCount  int    `json:"movedCount"`
	FailedCount int    `json:"failedCount"`
	Stats       *Stats `json:"stats,omitempty"`
}

// UndoPhoto is a file restored by undo.
type UndoPhoto struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Bucket Bucket `json:"bucket"`
}

// UndoFailure identifies a file still pending at its classified location.
type UndoFailure struct {
	Filename string `json:"filename"`
	Bucket   Bucket `json:"bucket"`
	Code     string `json:"code"`
}

// UndoResponse is returned after undo.
type UndoResponse struct {
	Failures []UndoFailure `json:"failures,omitempty"`
	Success  bool          `json:"success"`
	Photo    string        `json:"photo,omitempty"`
	Photos   []UndoPhoto   `json:"photos,omitempty"`
	Count    int           `json:"count"`
	Reason   string        `json:"reason,omitempty"`
	Stats    *Stats        `json:"stats,omitempty"`
}

// ExportRequest is POST /api/export.
type ExportRequest struct {
	Bucket      Bucket `json:"bucket"`
	Destination string `json:"destination"`
	BatchSize   int    `json:"batch_size,omitempty"`
	MaxBytes    int64  `json:"max_bytes,omitempty"`
	// Mode is "compressed" (default, JPEG ≤ max_bytes) or "original" (byte-for-byte copy).
	Mode  string   `json:"mode,omitempty"`
	Names []string `json:"names,omitempty"`
}

// ExportResponse is returned after exporting photos from a bucket.
type ExportResponse struct {
	Success     bool     `json:"success"`
	Destination string   `json:"destination"`
	BatchSize   int      `json:"batch_size"`
	MaxBytes    int64    `json:"max_bytes"`
	Mode        string   `json:"mode"`
	Exported    int      `json:"exported"`
	Failed      int      `json:"failed"`
	Batches     int      `json:"batches"`
	BatchDirs   []string `json:"batch_dirs"`
	Errors      []string `json:"errors,omitempty"`
}

// ConfigResponse is GET /api/config and successful PUT/choose.
type ConfigResponse struct {
	DirectoryID string `json:"directoryId"`
	Configured  bool   `json:"configured"`
	Root        string `json:"root,omitempty"`
	// Cancelled is set when POST /api/config/choose was dismissed by the user.
	Cancelled bool `json:"cancelled,omitempty"`
}

// ConfigRequest is PUT /api/config.
type ConfigRequest struct {
	Path string `json:"path"`
}

// ErrorBody is the nested error object in API failures.
type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ErrorResponse is the consistent API error envelope.
type ErrorResponse struct {
	Success bool      `json:"success"`
	Error   ErrorBody `json:"error"`
	Reason  string    `json:"reason,omitempty"`
}

// RevealResponse is returned after revealing a photo in the system file manager.
type RevealResponse struct {
	Success bool   `json:"success"`
	Path    string `json:"path,omitempty"`
}

// ExifMetadata is display EXIF for a photo (no GPS coordinates).
type ExifMetadata struct {
	Camera      string `json:"camera,omitempty"`
	Lens        string `json:"lens,omitempty"`
	FocalLength string `json:"focal_length,omitempty"`
	Aperture    string `json:"aperture,omitempty"`
	Shutter     string `json:"shutter,omitempty"`
	ISO         string `json:"iso,omitempty"`
	TakenAt     string `json:"taken_at,omitempty"`
	HasGPS      bool   `json:"has_gps"`
}

// SessionState is lightweight resume metadata (stored in .sorta/meta.json).
type SessionState struct {
	Mode       string `json:"mode"`
	LastPhoto  string `json:"lastPhoto"`
	LastBucket string `json:"lastBucket"`
}

// FavoritesState is starred (favourited) photo names (stored in .sorta/meta.json).
type FavoritesState struct {
	Names []string `json:"names"`
}

// StarRequest is PUT /api/photos/:filename/star.
type StarRequest struct {
	Starred bool `json:"starred"`
}

// StarResponse is returned after updating a photo's star.
type StarResponse struct {
	Success  bool   `json:"success"`
	Filename string `json:"filename"`
	Starred  bool   `json:"starred"`
}

// PreviewWarmupStatus is GET /api/preview/status (and POST /api/preview/warmup).
type PreviewWarmupStatus struct {
	Bucket  Bucket `json:"bucket"`
	Scope   string `json:"scope,omitempty"` // "directory" for full-library warmup
	Size    string `json:"size"`            // "thumb", "view", or "both"
	Total   int    `json:"total"`
	Ready   int    `json:"ready"`
	Pending int    `json:"pending"`
	Failed  int    `json:"failed"`
	Running bool   `json:"running"`
}
