package service

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/cyrano-janus/pcloud-mcp/internal/model"
	"github.com/cyrano-janus/pcloud-mcp/internal/policy"
)

type duplicateAPI struct {
	*fakeAPI
	files   map[int64]model.Metadata
	digests map[int64]string
	deletes []int64
}

func (f *duplicateAPI) Stat(_ context.Context, id int64) (model.Metadata, error) {
	return f.files[id], nil
}
func (f *duplicateAPI) Checksum(_ context.Context, id int64) (string, model.Metadata, error) {
	return f.digests[id], f.files[id], nil
}
func (f *duplicateAPI) DeleteFile(_ context.Context, id int64) (model.Metadata, error) {
	f.deletes = append(f.deletes, id)
	m := f.files[id]
	m.IsDeleted = true
	return m, nil
}
func duplicateFixture() (*Service, *duplicateAPI, context.Context, string) {
	digest := strings.Repeat("a", 64)
	files := map[int64]model.Metadata{
		11: {FileID: 11, ParentFolderID: 10, Name: "old.jpg", IsMine: true, Size: 42, Hash: 99, ContentType: "image/jpeg", Created: "Mon, 01 Jan 2024 00:00:00 +0000"},
		12: {FileID: 12, ParentFolderID: 10, Name: "new.jpg", IsMine: true, Size: 42, Hash: 99, ContentType: "image/jpeg", Created: "Tue, 02 Jan 2024 00:00:00 +0000"},
		13: {FileID: 13, ParentFolderID: 10, Name: "collision.jpg", IsMine: true, Size: 42, Hash: 99, ContentType: "image/jpeg"},
		14: {FileID: 14, ParentFolderID: 10, Name: "shared.jpg", IsMine: true, IsShared: true, Size: 42, Hash: 99, ContentType: "image/jpeg"},
	}
	root := model.Metadata{FolderID: 10, IsMine: true, IsFolder: true, Contents: []model.Metadata{files[11], files[12], files[13], files[14]}}
	base := &fakeAPI{user: 7, folders: map[int64]model.Metadata{10: root}}
	api := &duplicateAPI{fakeAPI: base, files: files, digests: map[int64]string{11: digest, 12: digest, 13: strings.Repeat("b", 64), 14: digest}}
	s := New(api, policy.Policy{UserID: 7, EnableDedupDelete: true}, 10, &bytes.Buffer{})
	ctx := policy.WithPrincipal(context.Background(), policy.Principal{UserID: 7, Write: true})
	return s, api, ctx, digest
}
func TestExactDuplicateScanAndDelete(t *testing.T) {
	s, api, ctx, digest := duplicateFixture()
	result, err := s.FindExactDuplicates(ctx, DuplicateScanInput{FolderID: 10})
	if err != nil || result.Truncated || len(result.Groups) != 1 || result.Groups[0].Keep.FileID != 11 || len(result.Groups[0].Duplicates) != 1 || result.Groups[0].Duplicates[0].FileID != 12 || result.Groups[0].SHA256 != digest {
		t.Fatalf("incorrect verified group: %+v, %v", result, err)
	}
	deleted, err := s.DeleteExactDuplicate(ctx, DeleteDuplicateInput{KeepFileID: 11, DeleteFileID: 12, ExpectedSHA256: digest})
	if err != nil || deleted.DeletedFileID != 12 || deleted.KeptFileID != 11 || deleted.Destination != "pCloud Trash" || len(api.deletes) != 1 || api.deletes[0] != 12 {
		t.Fatalf("incorrect deletion: %+v, %v", deleted, err)
	}
}
func TestExactDuplicateScanRemainsUsefulWhenChecksumBudgetReached(t *testing.T) {
	s, api, ctx, _ := duplicateFixture()
	root := api.folders[10]
	for id := int64(15); id <= 33; id++ {
		m := api.files[12]
		m.FileID = id
		m.Name = "copy-" + string(rune('a'+id-15)) + ".jpg"
		api.files[id] = m
		api.digests[id] = api.digests[12]
		root.Contents = append(root.Contents, m)
	}
	api.folders[10] = root
	result, err := s.FindExactDuplicates(ctx, DuplicateScanInput{FolderID: 10})
	if err != nil || !result.Truncated || result.Checksums != 20 || len(result.Groups) != 1 || result.Groups[0].Keep.FileID != 11 {
		t.Fatalf("checksum budget hid all duplicates: %+v, %v", result, err)
	}
}
func TestExactDuplicateDeletionFailsClosed(t *testing.T) {
	for _, name := range []string{"no write scope", "disabled", "wrong hash", "hash collision", "shared", "outside root", "stale", "audit failure", "same file", "older copy"} {
		t.Run(name, func(t *testing.T) {
			s, api, ctx, digest := duplicateFixture()
			in := DeleteDuplicateInput{KeepFileID: 11, DeleteFileID: 12, ExpectedSHA256: digest}
			switch name {
			case "no write scope":
				ctx = policy.WithPrincipal(ctx, policy.Principal{UserID: 7})
			case "disabled":
				s.policy.EnableDedupDelete = false
			case "wrong hash":
				in.ExpectedSHA256 = strings.Repeat("f", 64)
			case "hash collision":
				in.DeleteFileID = 13
			case "shared":
				in.DeleteFileID = 14
			case "outside root":
				m := api.files[12]
				m.ParentFolderID = 0
				api.files[12] = m
			case "stale":
				m := api.files[12]
				m.Hash = 100
				api.files[12] = m
			case "audit failure":
				s.audit = failingWriter{}
			case "same file":
				in.DeleteFileID = in.KeepFileID
			case "older copy":
				in.KeepFileID, in.DeleteFileID = 12, 11
			}
			if _, err := s.DeleteExactDuplicate(ctx, in); err == nil || len(api.deletes) != 0 {
				t.Fatalf("unsafe deletion accepted: %v, %+v", err, api.deletes)
			}
		})
	}
}
