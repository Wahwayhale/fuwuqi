package api

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxUploadBytes    int64 = 256 << 20
	maxExtractedBytes int64 = 1 << 30
	maxArchiveFiles         = 10_000
)

func extractArchive(src, dest string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()

	reader := bufio.NewReader(f)
	header, err := reader.Peek(4)
	if err != nil && err != io.EOF {
		return err
	}

	switch {
	case len(header) >= 4 && string(header[:4]) == "PK\x03\x04":
		return extractZip(src, dest)
	case len(header) >= 2 && header[0] == 0x1f && header[1] == 0x8b:
		gz, err := gzip.NewReader(reader)
		if err != nil {
			return fmt.Errorf("open gzip archive: %w", err)
		}
		defer gz.Close()
		return extractTar(tar.NewReader(gz), dest)
	case strings.EqualFold(filepath.Ext(src), ".tar"):
		return extractTar(tar.NewReader(reader), dest)
	default:
		return fmt.Errorf("unsupported or invalid archive format")
	}
}

func extractZip(src, dest string) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer r.Close()
	if len(r.File) > maxArchiveFiles {
		return fmt.Errorf("archive contains too many files")
	}

	var total int64
	for _, entry := range r.File {
		if entry.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("archive links are not allowed: %s", entry.Name)
		}
		target, err := safeArchivePath(dest, entry.Name)
		if err != nil {
			return err
		}
		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
			continue
		}
		if entry.UncompressedSize64 > uint64(maxExtractedBytes) || total+int64(entry.UncompressedSize64) > maxExtractedBytes {
			return fmt.Errorf("archive exceeds extracted size limit")
		}
		total += int64(entry.UncompressedSize64)

		in, err := entry.Open()
		if err != nil {
			return err
		}
		err = writeArchiveFile(target, entry.Mode().Perm(), in, int64(entry.UncompressedSize64))
		in.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func extractTar(r *tar.Reader, dest string) error {
	var total int64
	count := 0
	for {
		header, err := r.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		count++
		if count > maxArchiveFiles {
			return fmt.Errorf("archive contains too many files")
		}
		target, err := safeArchivePath(dest, header.Name)
		if err != nil {
			return err
		}

		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if header.Size < 0 || header.Size > maxExtractedBytes || total+header.Size > maxExtractedBytes {
				return fmt.Errorf("archive exceeds extracted size limit")
			}
			total += header.Size
			if err := writeArchiveFile(target, os.FileMode(header.Mode).Perm(), r, header.Size); err != nil {
				return err
			}
		default:
			return fmt.Errorf("archive entry type is not allowed: %s", header.Name)
		}
	}
}

func safeArchivePath(base, name string) (string, error) {
	if name == "" || strings.ContainsRune(name, '\x00') {
		return "", fmt.Errorf("invalid archive path")
	}
	name = strings.ReplaceAll(name, "\\", "/")
	if strings.HasPrefix(name, "/") || filepath.VolumeName(name) != "" {
		return "", fmt.Errorf("absolute archive path is not allowed: %s", name)
	}
	target := filepath.Join(base, filepath.FromSlash(name))
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("archive path escapes destination: %s", name)
	}
	return target, nil
}

func writeArchiveFile(target string, mode os.FileMode, src io.Reader, expected int64) error {
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode&0777)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(out, io.LimitReader(src, expected+1))
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if written != expected {
		return fmt.Errorf("archive entry size mismatch")
	}
	return nil
}

func detectProjectRoot(root string) string {
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || !entries[0].IsDir() {
		return root
	}
	return filepath.Join(root, entries[0].Name())
}
