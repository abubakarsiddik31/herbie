package ingest

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

// SweepDocs is the documents-table slice the sweeper needs.
type SweepDocs interface {
	ExistingIDs(ctx context.Context, ids []string) (map[string]struct{}, error)
	ListReadyObjectRefs(ctx context.Context) ([]storage.DocObjectRef, error)
}

// SweepVectors lists and drops indexed documents.
type SweepVectors interface {
	ListDocumentIDs(ctx context.Context) ([]string, error)
	DeleteDocument(ctx context.Context, documentID string) error
}

// SweepObjects lists and drops stored objects.
type SweepObjects interface {
	List(ctx context.Context, prefix string) ([]storage.ObjectInfo, error)
	Delete(ctx context.Context, key string) error
}

// SweepImages tells the sweeper which generated-image ids still have a
// gallery row. Optional: without it image objects are left alone.
type SweepImages interface {
	ExistingIDs(ctx context.Context, ids []string) (map[string]struct{}, error)
}

// SweepAudio expires voice-message clips that were recorded but never sent.
type SweepAudio interface {
	ExpireUnattached(ctx context.Context, before time.Time) ([]string, error)
}

// SweepResult counts what one pass found.
type SweepResult struct {
	OrphanVectors  int // document ids in Weaviate with no row (deleted)
	OrphanObjects  int // stored objects with no row (deleted)
	MissingObjects int // ready rows whose original is gone (reported only)
	ExpiredClips   int // unsent voice-message clips removed
}

// Sweeper reconciles Postgres, Weaviate and MinIO. Postgres is the source of
// truth: an upload creates the row first and a delete removes it last, so
// anything in the other stores without a row is debris. Grace protects an
// object whose row is about to be (or was just) written.
type Sweeper struct {
	Docs    SweepDocs
	Vectors SweepVectors
	Objects SweepObjects
	// Images, when set, lets the sweeper reclaim <user>/images/<id>.<ext>
	// objects whose gallery row is gone.
	Images SweepImages
	// Audio, when set, expires unsent voice clips older than AudioTTL
	// (default 24h) and drops their objects.
	Audio    SweepAudio
	AudioTTL time.Duration
	Grace    time.Duration
	Log      *slog.Logger
	Now      func() time.Time
}

// DocIDFromKey extracts the document id from an object key laid out as
// user/documents/<id>/<file>, user/projects/<project>/<id>/<file> or
// user/conversations/<conversation>/<id>/<file> (chat attachments).
func DocIDFromKey(key string) (string, bool) {
	seg := strings.Split(key, "/")
	switch {
	case len(seg) >= 4 && seg[1] == "documents":
		return seg[2], true
	case len(seg) >= 5 && (seg[1] == "projects" || seg[1] == "conversations"):
		return seg[3], true
	}
	return "", false
}

// ImageIDFromKey extracts the gallery image id from user/images/<id>.<ext>.
func ImageIDFromKey(key string) (string, bool) {
	seg := strings.Split(key, "/")
	if len(seg) != 3 || seg[1] != "images" || seg[2] == "" {
		return "", false
	}
	id := seg[2]
	if i := strings.IndexByte(id, '.'); i > 0 {
		id = id[:i]
	}
	return id, true
}

func (s *Sweeper) Sweep(ctx context.Context) (SweepResult, error) {
	var res SweepResult
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}

	if s.Vectors != nil {
		ids, err := s.Vectors.ListDocumentIDs(ctx)
		if err != nil {
			return res, err
		}
		have, err := s.Docs.ExistingIDs(ctx, ids)
		if err != nil {
			return res, err
		}
		for _, id := range ids {
			if _, ok := have[id]; ok {
				continue
			}
			if err := s.Vectors.DeleteDocument(ctx, id); err != nil {
				s.Log.Error("sweep: delete orphan vectors", "document", id, "err", err)
				continue
			}
			res.OrphanVectors++
		}
	}

	if s.Objects != nil {
		objs, err := s.Objects.List(ctx, "")
		if err != nil {
			return res, err
		}
		keyIDs := map[string]string{}
		var ids, imageIDs []string
		imageKeys := map[string]string{}
		for _, o := range objs {
			if id, ok := DocIDFromKey(o.Key); ok {
				keyIDs[o.Key] = id
				ids = append(ids, id)
			} else if id, ok := ImageIDFromKey(o.Key); ok && s.Images != nil {
				imageKeys[o.Key] = id
				imageIDs = append(imageIDs, id)
			}
		}
		have, err := s.Docs.ExistingIDs(ctx, ids)
		if err != nil {
			return res, err
		}
		haveImages := map[string]struct{}{}
		if len(imageIDs) > 0 {
			if haveImages, err = s.Images.ExistingIDs(ctx, imageIDs); err != nil {
				return res, err
			}
		}
		present := map[string]struct{}{}
		for _, o := range objs {
			present[o.Key] = struct{}{}
			id, ok := keyIDs[o.Key]
			exists := have
			if !ok {
				if id, ok = imageKeys[o.Key]; !ok {
					continue
				}
				exists = haveImages
			}
			if _, ok := exists[id]; ok || now().Sub(o.LastModified) < s.Grace {
				continue
			}
			if err := s.Objects.Delete(ctx, o.Key); err != nil {
				s.Log.Error("sweep: delete orphan object", "key", o.Key, "err", err)
				continue
			}
			res.OrphanObjects++
		}
		refs, err := s.Docs.ListReadyObjectRefs(ctx)
		if err != nil {
			return res, err
		}
		for _, r := range refs {
			if _, ok := present[r.ObjectKey]; !ok {
				res.MissingObjects++
				s.Log.Warn("sweep: ready document has no original", "document", r.ID, "key", r.ObjectKey)
			}
		}
	}
	if s.Audio != nil && s.Objects != nil {
		ttl := s.AudioTTL
		if ttl <= 0 {
			ttl = 24 * time.Hour
		}
		keys, err := s.Audio.ExpireUnattached(ctx, now().Add(-ttl))
		if err != nil {
			return res, err
		}
		for _, k := range keys {
			if err := s.Objects.Delete(ctx, k); err != nil {
				s.Log.Error("sweep: delete expired clip", "key", k, "err", err)
				continue
			}
			res.ExpiredClips++
		}
	}
	return res, nil
}

// Run sweeps once shortly after start and then every interval until ctx ends.
func (s *Sweeper) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTimer(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if res, err := s.Sweep(ctx); err != nil {
				s.Log.Error("sweep failed", "err", err)
			} else if res.OrphanVectors+res.OrphanObjects+res.MissingObjects+res.ExpiredClips > 0 {
				s.Log.Info("sweep", "orphanVectors", res.OrphanVectors, "orphanObjects", res.OrphanObjects, "missingObjects", res.MissingObjects, "expiredClips", res.ExpiredClips)
			}
			t.Reset(interval)
		}
	}
}
