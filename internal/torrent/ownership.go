package torrent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/anacrolix/torrent/metainfo"
	btstorage "github.com/anacrolix/torrent/storage"
	"github.com/nexora-dl/nexora/internal/storage"
)

// The file backend promotes .part by rename. Claim only files we actually
// create, on first write (also handles magnet metadata and file selection).
type ownedStorage struct {
	btstorage.ClientImpl
	dir, id string
	db      *Store
}

type ownedPiece struct {
	btstorage.PieceImpl
	offset int64
	claim  func(int64, int64) error
}

func (p ownedPiece) WriteAt(b []byte, off int64) (int, error) {
	start := p.offset + off
	if err := p.claim(start, start+int64(len(b))); err != nil {
		return 0, err
	}
	return p.PieceImpl.WriteAt(b, off)
}

func (s ownedStorage) OpenTorrent(ctx context.Context, info *metainfo.Info, hash metainfo.Hash) (btstorage.TorrentImpl, error) {
	impl, err := s.ClientImpl.OpenTorrent(ctx, info, hash)
	if err != nil {
		return impl, err
	}
	files := info.UpvertedFiles()
	var mu sync.Mutex
	seen := make([]bool, len(files))
	claim := func(start, end int64) error {
		i := sort.Search(len(files), func(i int) bool { return files[i].TorrentOffset+files[i].Length > start })
		for ; i < len(files) && files[i].TorrentOffset < end; i++ {
			mu.Lock()
			if !seen[i] {
				f := files[i]
				parts := f.BestPath()
				if info.BestName() != metainfo.NoName {
					parts = append([]string{info.BestName()}, parts...)
				}
				rel := filepath.Join(parts...)
				if rel == "" || rel == "." {
					rel = hash.HexString()
				}
				if err := s.db.claimPart(s.id, s.dir, rel); err != nil {
					mu.Unlock()
					return err
				}
				seen[i] = true
			}
			mu.Unlock()
		}
		return nil
	}
	piece := impl.Piece
	impl.Piece = func(p metainfo.Piece) btstorage.PieceImpl { return ownedPiece{piece(p), p.Offset(), claim} }
	return impl, nil
}

func (s *Store) claimPart(id, dir, rel string) error {
	if !filepath.IsLocal(rel) {
		return fmt.Errorf("invalid torrent path %q", rel)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if _, err := root.Lstat(rel); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := root.MkdirAll(filepath.Dir(rel), 0755); err != nil {
		return err
	}
	f, err := root.OpenFile(rel+".part", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if os.IsExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	identity, err := storage.FileIdentity(f)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("INSERT OR REPLACE INTO torrent_files(job_id,path,identity) VALUES(?,?,?)", id, rel, identity)
	return err
}

func (s *Store) removeOwned(id, dir string) error {
	rows, err := s.db.Query("SELECT path,identity FROM torrent_files WHERE job_id=?", id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var rel, identity string
		if err := rows.Scan(&rel, &identity); err != nil {
			return err
		}
		if !filepath.IsLocal(rel) {
			return fmt.Errorf("invalid torrent path %q", rel)
		}
		path := filepath.Join(dir, rel)
		if _, err := os.Lstat(path + ".part"); err == nil {
			path += ".part"
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := storage.RemoveOwned(path, identity); err != nil {
			return err
		}
	}
	return rows.Err()
}
