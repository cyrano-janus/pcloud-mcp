package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/cyrano-janus/pcloud-mcp/internal/model"
)

// checksumSource is separate from API so existing read-only test doubles keep
// working. The production pCloud client implements both methods.
type checksumSource interface {
	Checksum(context.Context, int64) (string, model.Metadata, error)
}
type duplicateDeleter interface {
	DeleteFile(context.Context, int64) (model.Metadata, error)
}

type DuplicateScanInput struct {
	FolderID        int64 `json:"folder_id"`
	IncludeAllFiles bool  `json:"include_all_files,omitempty"`
}
type DuplicateGroup struct {
	SHA256     string           `json:"sha256"`
	Size       int64            `json:"size"`
	Keep       model.Metadata   `json:"keep"`
	Duplicates []model.Metadata `json:"duplicates"`
}
type DuplicateScanResult struct {
	Groups         []DuplicateGroup `json:"groups"`
	FoldersScanned int              `json:"folders_scanned"`
	FilesScanned   int              `json:"files_scanned"`
	Checksums      int              `json:"checksums"`
	Truncated      bool             `json:"truncated"`
	SelectionRule  string           `json:"selection_rule"`
}

func eligibleDuplicate(m model.Metadata, all bool) bool {
	if m.IsShared || !m.IsMine || m.IsFolder || m.FileID <= 0 || m.Size < 0 {
		return false
	}
	if all {
		return true
	}
	ext := strings.ToLower(path.Ext(m.Name))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".heic", ".heif", ".avif", ".tif", ".tiff", ".bmp", ".mp4", ".mov", ".webm", ".mkv", ".avi", ".m4v":
		return strings.HasPrefix(m.ContentType, "image/") || strings.HasPrefix(m.ContentType, "video/")
	}
	return false
}
func sameVersion(a, b model.Metadata) bool {
	return a.FileID == b.FileID && a.ParentFolderID == b.ParentFolderID && a.Name == b.Name && a.IsMine && b.IsMine && !a.IsShared && !b.IsShared && !a.IsFolder && !b.IsFolder && a.Size == b.Size && a.Hash == b.Hash && a.Modified == b.Modified
}
func createdBefore(a, b model.Metadata) bool {
	at, ae := time.Parse(time.RFC1123Z, a.Created)
	bt, be := time.Parse(time.RFC1123Z, b.Created)
	if ae == nil && be == nil && !at.Equal(bt) {
		return at.Before(bt)
	}
	if ae == nil && be != nil {
		return true
	}
	if ae != nil && be == nil {
		return false
	}
	return a.FileID < b.FileID
}

// FindExactDuplicates scans a bounded subtree and verifies every reported pair
// using pCloud's SHA-256. Incomplete scans are explicitly marked truncated.
func (s *Service) FindExactDuplicates(ctx context.Context, in DuplicateScanInput) (DuplicateScanResult, error) {
	out := DuplicateScanResult{Groups: []DuplicateGroup{}, SelectionRule: "oldest created timestamp, then lowest file ID; shared files excluded"}
	if _, err := s.identity(ctx, "find_exact_duplicates"); err != nil {
		return out, err
	}
	source, ok := s.api.(checksumSource)
	if !ok {
		return out, errors.New("checksum source unavailable")
	}
	type node struct {
		id    int64
		depth int
	}
	queue := []node{{in.FolderID, 0}}
	seen := map[int64]bool{}
	type key struct {
		size int64
		hash uint64
	}
	candidates := map[key][]model.Metadata{}
	budget := 100
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if out.FoldersScanned >= 20 || budget <= 0 {
			out.Truncated = true
			break
		}
		n := queue[0]
		queue = queue[1:]
		if seen[n.id] {
			out.Truncated = true
			continue
		}
		seen[n.id] = true
		folder, err := s.folder(ctx, n.id, &budget)
		if err != nil {
			return out, err
		}
		out.FoldersScanned++
		for _, m := range folder.Contents {
			if out.FilesScanned >= 2000 {
				out.Truncated = true
				break
			}
			if !validChild(m, n.id) {
				continue
			}
			if m.IsFolder {
				if n.depth < 8 && len(queue) < 100 {
					queue = append(queue, node{m.FolderID, n.depth + 1})
				} else {
					out.Truncated = true
				}
				continue
			}
			out.FilesScanned++
			if eligibleDuplicate(m, in.IncludeAllFiles) {
				m.Contents = nil
				k := key{m.Size, m.Hash}
				candidates[k] = append(candidates[k], m)
			}
		}
		if out.FilesScanned >= 2000 {
			break
		}
	}
	keys := make([]key, 0, len(candidates))
	for k, files := range candidates {
		if len(files) > 1 {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].size == keys[j].size {
			return keys[i].hash < keys[j].hash
		}
		return keys[i].size > keys[j].size
	})
	for _, k := range keys {
		files := candidates[k]
		remaining := 20 - out.Checksums
		if remaining < 2 {
			out.Truncated = true
			break
		}
		sort.Slice(files, func(i, j int) bool { return createdBefore(files[i], files[j]) })
		if len(files) > remaining {
			files = files[:remaining]
			out.Truncated = true
		}
		byDigest := map[string][]model.Metadata{}
		for _, m := range files {
			if err := ctx.Err(); err != nil {
				return out, err
			}
			budget := 100
			current, err := s.file(ctx, m.FileID, &budget)
			if err != nil {
				return out, err
			}
			if !sameVersion(m, current) {
				out.Truncated = true
				continue
			}
			digest, checked, err := source.Checksum(ctx, m.FileID)
			out.Checksums++
			if err != nil {
				return out, err
			}
			if !sameVersion(current, checked) {
				out.Truncated = true
				continue
			}
			byDigest[digest] = append(byDigest[digest], current)
		}
		for digest, group := range byDigest {
			if len(group) < 2 {
				continue
			}
			sort.Slice(group, func(i, j int) bool { return createdBefore(group[i], group[j]) })
			out.Groups = append(out.Groups, DuplicateGroup{SHA256: digest, Size: k.size, Keep: group[0], Duplicates: group[1:]})
		}
	}
	sort.Slice(out.Groups, func(i, j int) bool { return out.Groups[i].Keep.FileID < out.Groups[j].Keep.FileID })
	return out, nil
}

type DeleteDuplicateInput struct {
	KeepFileID      int64  `json:"keep_file_id"`
	DeleteFileID    int64  `json:"delete_file_id"`
	ExpectedSHA256  string `json:"expected_sha256"`
	IncludeAllFiles bool   `json:"include_all_files,omitempty"`
}
type DeleteDuplicateResult struct {
	DeletedFileID int64  `json:"deleted_file_id"`
	KeptFileID    int64  `json:"kept_file_id"`
	SHA256        string `json:"sha256"`
	Destination   string `json:"destination"`
}

// DeleteExactDuplicate retains an independently verified keeper. pCloud has no
// conditional delete, so a concurrent provider-side edit remains a narrow race.
func (s *Service) DeleteExactDuplicate(ctx context.Context, in DeleteDuplicateInput) (DeleteDuplicateResult, error) {
	var out DeleteDuplicateResult
	if in.KeepFileID <= 0 || in.DeleteFileID <= 0 || in.KeepFileID == in.DeleteFileID || len(in.ExpectedSHA256) != 64 {
		return out, ErrInput
	}
	if _, err := hex.DecodeString(in.ExpectedSHA256); err != nil {
		return out, ErrInput
	}
	if _, err := s.identity(ctx, "delete_exact_duplicate"); err != nil {
		return out, err
	}
	source, ok := s.api.(checksumSource)
	if !ok {
		return out, errors.New("checksum source unavailable")
	}
	deleter, ok := s.api.(duplicateDeleter)
	if !ok {
		return out, errors.New("delete source unavailable")
	}
	budget := 100
	keep, err := s.file(ctx, in.KeepFileID, &budget)
	if err != nil {
		return out, err
	}
	remove, err := s.file(ctx, in.DeleteFileID, &budget)
	if err != nil {
		return out, err
	}
	if !eligibleDuplicate(keep, in.IncludeAllFiles) || !eligibleDuplicate(remove, in.IncludeAllFiles) || keep.Size != remove.Size || keep.Hash != remove.Hash {
		return out, ErrInput
	}
	if createdBefore(remove, keep) {
		return out, errors.New("older copy must be retained")
	}
	for _, m := range []model.Metadata{keep, remove} {
		digest, checked, err := source.Checksum(ctx, m.FileID)
		if err != nil {
			return out, err
		}
		if !sameVersion(m, checked) || !strings.EqualFold(digest, in.ExpectedSHA256) {
			return out, errors.New("duplicate changed or checksum mismatch")
		}
	}
	// Confirm that the survivor still exists immediately before deleting.
	budget = 100
	latest, err := s.file(ctx, keep.FileID, &budget)
	if err != nil || !sameVersion(keep, latest) {
		return out, errors.New("keeper changed before deletion")
	}
	budget = 100
	latest, err = s.file(ctx, remove.FileID, &budget)
	if err != nil || !sameVersion(remove, latest) {
		return out, errors.New("duplicate changed before deletion")
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return out, errors.New("request ID unavailable")
	}
	requestID := hex.EncodeToString(random[:])
	if err := s.auditEvent(requestID, "delete_exact_duplicate", "started", remove.FileID); err != nil {
		return out, errors.New("delete refused: audit unavailable")
	}
	deleted, err := deleter.DeleteFile(ctx, remove.FileID)
	if err == nil && (!deleted.IsDeleted || !sameVersion(remove, deleted)) {
		err = errors.New("delete outcome uncertain: inspect pCloud trash before retry")
	}
	status := "succeeded"
	if err != nil {
		status = "failed_or_unknown"
	}
	if auditErr := s.auditEvent(requestID, "delete_exact_duplicate", status, remove.FileID); auditErr != nil {
		return out, errors.New("delete outcome uncertain: final audit failed")
	}
	if err != nil {
		return out, err
	}
	return DeleteDuplicateResult{remove.FileID, keep.FileID, strings.ToLower(in.ExpectedSHA256), "pCloud Trash"}, nil
}
