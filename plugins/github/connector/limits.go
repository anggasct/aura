package connector

const (
	maxBodyBytes           = 32 << 10
	maxPatchBytes          = 8 << 10
	maxCommentBytes        = 4 << 10
	maxCheckSummaryBytes   = 1 << 10
	minDiffBytes           = 1024
	defaultDiffBytes       = 65536
	maxDiffBytes           = 131072
	maxTitleBytes          = 512
	maxURLBytes            = 2048
	maxMetadataBytes       = 256
	maxLabelsPerItem       = 20
	maxAssigneesPerItem    = 20
	maxWriteTitleBytes     = 256
	maxWriteBodyBytes      = 1200
	maxIdempotencyKeyBytes = 256
	maxInputLabels         = 10
	maxInputLabelBytes     = 64
	maxNumber              = 1_000_000_000
	maxPage                = 100
	defaultPRPerPage       = 15
	maxPRPerPage           = 30
	defaultFilesPerPage    = 30
	maxFilesPerPage        = 50
	defaultReviewsPerPage  = 30
	maxReviewsPerPage      = 50
	defaultIssuesPerPage   = 15
	maxIssuesPerPage       = 30
	defaultCommentsLimit   = 10
	maxCommentsLimit       = 20
	defaultChecksPerPage   = 30
	maxChecksPerPage       = 50
)
