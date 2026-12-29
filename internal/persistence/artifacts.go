package persistence

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/artifact"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// DefaultUploadRetention is the configured fallback for new standalone uploads.
const DefaultUploadRetention = 14 * 24 * time.Hour

// ArtifactIndex stores publication metadata on the same database as Run records.
// A zero UploadRetention uses the default; an optional Now allows controlled time.
type ArtifactIndex struct {
	DB              *sql.DB
	UploadRetention time.Duration
	Now             func() time.Time
}

var _ artifact.Index = ArtifactIndex{}

// ScriptSource describes the exact version used as a starting point for edits.
type ScriptSource struct {
	Ref       contract.Ref `json:"ref"`
	Name      string       `json:"name"`
	SizeBytes int64        `json:"size_bytes"`
}

// IndexedArtifact includes historical metadata even when the body cannot be used.
type IndexedArtifact struct {
	artifact.Record
	CopiedFrom   *ScriptSource
	PublishedAt  time.Time
	ExpiresAt    *time.Time
	Retained     bool
	Availability string
}

const artifactSelect = "SELECT COALESCE(a.upload_project_id,'')," + artifactBodyColumns

// Project ownership is in the database dump. A pre-006 snapshot can read
// these same immutable body references without an upload_project_id column.
const artifactBodyColumns = `a.file_id, a.version, a.kind, a.schema_version, COALESCE(a.requested_file_id,''),
		a.original_name, a.body_key, a.sha256, a.size_bytes, a.request_digest,
		COALESCE(a.upload_key,''), COALESCE(a.producer_attempt,''), COALESCE(a.producer_output,''), a.fact_id,
		a.published_at, a.expires_at, a.retained, a.availability, r.finished_at, r.artifact_retention_ms,
		CASE WHEN a.kind='project-script' THEN a.source_ref->'copied_from' END
	FROM artifacts a LEFT JOIN runs r ON a.producer_run = r.run_id`

// Lookup resolves an original upload or runtime publication identity.
func (s ArtifactIndex) Lookup(ctx context.Context, identity artifact.PublicationIdentity) (artifact.Record, error) {
	if err := checkPublicationIdentity(identity); err != nil {
		return artifact.Record{}, err
	}
	var row *sql.Row
	if identity.UploadKey != "" {
		row = s.DB.QueryRowContext(ctx, artifactSelect+" WHERE a.upload_key = $1", identity.UploadKey)
	} else {
		row = s.DB.QueryRowContext(ctx, artifactSelect+
			" WHERE a.producer_attempt = $1 AND a.producer_output = $2 AND a.fact_id = $3",
			identity.AttemptID, identity.OutputSlot, identity.FactID)
	}
	indexed, err := scanArtifact(row, s.now())
	return indexed.Record, err
}

// Find reads the exact indexed file version used by query and preview.
func (s ArtifactIndex) Find(ctx context.Context, ref contract.Ref) (IndexedArtifact, error) {
	return s.find(ctx, s.DB, ref)
}

func (s ArtifactIndex) find(ctx context.Context, db queryRower, ref contract.Ref) (IndexedArtifact, error) {
	version, err := strconv.ParseInt(ref.Version, 10, 64)
	if err != nil || version <= 0 || strconv.FormatInt(version, 10) != ref.Version || ref.ID == "" {
		return IndexedArtifact{}, artifact.ErrNotIndexed
	}
	return scanArtifact(db.QueryRowContext(ctx, artifactSelect+" WHERE a.file_id = $1 AND a.version = $2", ref.ID, version), s.now())
}

// Create allocates and registers one immutable file version. The shared Go
// publisher serializes allocation; PostgreSQL keys prevent duplicate identities.
func (s ArtifactIndex) Create(ctx context.Context, candidate artifact.Record) (artifact.Record, error) {
	if candidate.SourceRef != (contract.Ref{}) && (candidate.Identity.UploadKey == "" || candidate.RequestedFileID != "" ||
		candidate.ProjectID == "" || candidate.Kind.ID != "project-script" || !candidate.SourceRef.Valid()) {
		return artifact.Record{}, artifact.ErrNotIndexed
	}
	if err := checkPublicationIdentity(candidate.Identity); err != nil {
		return artifact.Record{}, err
	}
	if !candidate.Kind.Valid() || (candidate.RequestedFileID != "" && candidate.Identity.UploadKey == "") {
		return artifact.Record{}, errors.New("invalid artifact kind or target file")
	}
	published := s.now()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return artifact.Record{}, fmt.Errorf("begin publication index transaction: %w", err)
	}
	defer tx.Rollback()
	fileID, version, err := nextArtifactVersion(ctx, tx, candidate)
	if err != nil {
		return artifact.Record{}, err
	}
	if candidate.Identity.UploadKey != "" {
		retention := s.UploadRetention
		if retention == 0 {
			retention = DefaultUploadRetention
		}
		if retention < time.Microsecond {
			return artifact.Record{}, errors.New("artifact upload retention must be positive")
		}
		err = insertUpload(ctx, tx, candidate, fileID, version, published, published.Add(retention))
	} else {
		err = insertRuntimeArtifact(ctx, tx, candidate, fileID, published)
	}
	if err != nil {
		return artifact.Record{}, err
	}
	indexed, err := scanArtifact(tx.QueryRowContext(ctx, artifactSelect+" WHERE a.file_id = $1 AND a.version = $2", fileID, version), published)
	if err != nil {
		return artifact.Record{}, err
	}
	if err := tx.Commit(); err != nil {
		return artifact.Record{}, fmt.Errorf("commit artifact index: %w: %w", artifact.ErrIndexCommitUnknown, err)
	}
	return indexed.Record, nil
}

func checkPublicationIdentity(identity artifact.PublicationIdentity) error {
	if identity.UploadKey != "" && identity.AttemptID == "" && identity.OutputSlot == "" && identity.FactID == "" ||
		identity.UploadKey == "" && identity.AttemptID != "" && identity.OutputSlot != "" {
		return nil
	}
	return errors.New("artifact publication requires exactly one upload key or runtime output identity")
}

func nextArtifactVersion(ctx context.Context, tx *sql.Tx, candidate artifact.Record) (string, int64, error) {
	fileID := candidate.RequestedFileID
	if fileID == "" {
		return newRecordID(), 1, nil
	}
	var last int64
	var kind, project string
	var upload bool
	err := tx.QueryRowContext(ctx, `
		SELECT version, kind, COALESCE(upload_project_id,''), upload_key IS NOT NULL FROM artifacts WHERE file_id = $1 ORDER BY version DESC LIMIT 1`, fileID).
		Scan(&last, &kind, &project, &upload)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, artifact.ErrNotIndexed
	}
	if err != nil {
		return "", 0, fmt.Errorf("read latest uploaded version: %w", err)
	}
	if !upload || project != candidate.ProjectID || kind != candidate.Kind.ID || last == math.MaxInt64 {
		return "", 0, artifact.ErrPublicationConflict
	}
	return fileID, last + 1, nil
}

// Keep the source available until commit. Never trust a client-supplied display name.
func scriptSource(ctx context.Context, tx *sql.Tx, c artifact.Record, now time.Time) ([]byte, error) {
	if c.SourceRef.ID == "" {
		return nil, nil
	}
	version, err := strconv.ParseInt(c.SourceRef.Version, 10, 64)
	if err != nil || version <= 0 || strconv.FormatInt(version, 10) != c.SourceRef.Version {
		return nil, artifact.ErrNotIndexed
	}
	src := ScriptSource{Ref: c.SourceRef}
	var available bool
	err = tx.QueryRowContext(ctx, `
		SELECT original_name,size_bytes,availability='available' AND (retained OR expires_at > $5)
		FROM artifacts WHERE file_id=$1 AND version=$2 AND upload_project_id=$3
		AND upload_key IS NOT NULL AND kind='project-script' AND schema_version=$4 FOR SHARE`,
		src.Ref.ID, version, c.ProjectID, c.Kind.Version, now).Scan(&src.Name, &src.SizeBytes, &available)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, artifact.ErrNotIndexed
	}
	if err != nil {
		return nil, fmt.Errorf("lock script source: %w", err)
	}
	if !available {
		return nil, artifact.ErrUnavailable
	}
	return json.Marshal(map[string]ScriptSource{"copied_from": src})
}

func insertUpload(ctx context.Context, tx *sql.Tx, c artifact.Record, fileID string, version int64, published, expires time.Time) error {
	source, err := scriptSource(ctx, tx, c, published)
	if err != nil {
		return err
	}
	var id string
	err = tx.QueryRowContext(ctx, `
		INSERT INTO artifacts (
			artifact_id,file_id,version,kind,schema_version,original_name,requested_file_id,body_key,sha256,
			size_bytes,published_at,expires_at,availability,upload_key,request_digest,upload_project_id,retained,source_ref
		) VALUES ($1,$2,$3,$4,$5,$6,NULLIF($7,''),$8,$9,$10,$11,$12,'available',$13,$14,NULLIF($15,''),$16,$17)
		ON CONFLICT (upload_key) DO NOTHING RETURNING artifact_id`,
		newRecordID(), fileID, version, c.Kind.ID, c.Kind.Version, c.OriginalName, c.RequestedFileID, c.Body.Key,
		c.Body.SHA256, c.Body.SizeBytes, published, expires, c.Identity.UploadKey, c.RequestDigest, c.ProjectID, c.Kind.ID == "project-script" || c.Kind.ID == "parameter-template", source).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return artifact.ErrPublicationConflict
	}
	if err != nil {
		return fmt.Errorf("insert uploaded artifact version: %w", err)
	}
	return nil
}

func insertRuntimeArtifact(ctx context.Context, tx *sql.Tx, c artifact.Record, fileID string, published time.Time) error {
	var runID, stepKey string
	err := tx.QueryRowContext(ctx, `
		SELECT run_id, step_key FROM attempts WHERE attempt_id = $1`, c.Identity.AttemptID).Scan(&runID, &stepKey)
	if err != nil {
		return fmt.Errorf("resolve artifact producer: %w", err)
	}
	var id string
	err = tx.QueryRowContext(ctx, `
		INSERT INTO artifacts (
			artifact_id,file_id,version,kind,schema_version,original_name,body_key,sha256,size_bytes,
			published_at,availability,request_digest,producer_run,producer_step,producer_attempt,producer_output,fact_id
		) VALUES ($1,$2,1,$3,$4,$5,$6,$7,$8,$9,'available',$10,$11,$12,$13,$14,$15)
		ON CONFLICT (producer_attempt,producer_output,fact_id) WHERE producer_attempt IS NOT NULL
		DO NOTHING RETURNING artifact_id`, newRecordID(), fileID, c.Kind.ID, c.Kind.Version, c.OriginalName,
		c.Body.Key, c.Body.SHA256, c.Body.SizeBytes, published, c.RequestDigest, runID, stepKey, c.Identity.AttemptID,
		c.Identity.OutputSlot, c.Identity.FactID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return artifact.ErrPublicationConflict
	}
	if err != nil {
		return fmt.Errorf("insert runtime artifact version: %w", err)
	}
	if c.ReportedRows != nil {
		if err := tx.QueryRowContext(ctx, "SELECT run_id FROM runs WHERE run_id=$1 FOR UPDATE", runID).Scan(&runID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO run_events(run_id,seq,step_key,attempt_id,kind,occurred_at,observed_at,payload)
    SELECT $1,COALESCE(max(seq),0)+1,$2,$3,'generation_manifest',$4,$4,
    jsonb_build_object('reported_rows',$5::int,'file_id',$6::text,'request_digest',$7::text)
    FROM run_events WHERE run_id=$1`, runID, stepKey, c.Identity.AttemptID, published, *c.ReportedRows, fileID, c.RequestDigest)
		return err
	}
	return nil
}

func scanArtifact(row interface{ Scan(...any) error }, now time.Time) (IndexedArtifact, error) {
	var result IndexedArtifact
	var version int64
	var uploadExpiry, finished sql.NullTime
	var retention sql.NullInt64
	var source []byte
	err := row.Scan(&result.ProjectID, &result.Ref.ID, &version, &result.Kind.ID, &result.Kind.Version, &result.RequestedFileID,
		&result.OriginalName, &result.Body.Key, &result.Body.SHA256, &result.Body.SizeBytes, &result.RequestDigest,
		&result.Identity.UploadKey, &result.Identity.AttemptID, &result.Identity.OutputSlot, &result.Identity.FactID,
		&result.PublishedAt, &uploadExpiry, &result.Retained, &result.Availability, &finished, &retention, &source)
	if errors.Is(err, sql.ErrNoRows) {
		return IndexedArtifact{}, artifact.ErrNotIndexed
	}
	if err != nil {
		return IndexedArtifact{}, fmt.Errorf("read artifact index: %w", err)
	}
	if len(source) > 0 {
		var src ScriptSource
		if err := json.Unmarshal(source, &src); err != nil || !src.Ref.Valid() || src.Ref.ID == result.Ref.ID || src.SizeBytes <= 0 {
			return IndexedArtifact{}, errors.New("invalid indexed script source")
		}
		result.CopiedFrom = &src
		result.SourceRef = src.Ref
	}
	result.Ref.Version = strconv.FormatInt(version, 10)
	result.PublishedAt = result.PublishedAt.UTC()
	if err := result.resolveAvailability(now, uploadExpiry, finished, retention); err != nil {
		return IndexedArtifact{}, err
	}
	return result, nil
}

func (result *IndexedArtifact) resolveAvailability(now time.Time, uploadExpiry, finished sql.NullTime, retention sql.NullInt64) error {
	if !result.Retained {
		switch {
		case uploadExpiry.Valid:
			expiry := uploadExpiry.Time.UTC()
			result.ExpiresAt = &expiry
		case finished.Valid:
			if !retention.Valid || retention.Int64 <= 0 || retention.Int64 > math.MaxInt64/int64(time.Millisecond) {
				return errors.New("invalid producer retention in artifact index")
			}
			expiry := finished.Time.UTC().Add(time.Duration(retention.Int64) * time.Millisecond)
			result.ExpiresAt = &expiry
		}
	}
	result.ExpiredForNewUse = result.Availability == "expired" || result.ExpiresAt != nil && !now.Before(*result.ExpiresAt)
	result.Available = result.Availability == "available" && !result.ExpiredForNewUse
	return nil
}

func (s ArtifactIndex) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC().Truncate(time.Microsecond)
	}
	return time.Now().UTC().Truncate(time.Microsecond)
}

func newRecordID() string {
	var key [16]byte
	rand.Read(key[:])
	return hex.EncodeToString(key[:])
}

// ListSamples returns uploaded versions of one kind scoped to one Infra project.
func (s ArtifactIndex) ListSamples(ctx context.Context, project string, kind contract.Ref, offset, limit int) ([]IndexedArtifact, error) {
	rows, err := s.DB.QueryContext(ctx, artifactSelect+`
WHERE a.upload_project_id=$1 AND a.kind=$4 AND a.schema_version=$5
ORDER BY a.published_at DESC,a.file_id DESC,a.version DESC LIMIT $2 OFFSET $3`, project, limit, offset, kind.ID, kind.Version)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := s.now()
	var out []IndexedArtifact
	for rows.Next() {
		v, err := scanArtifact(rows, now)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
