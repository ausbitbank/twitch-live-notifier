package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func isArchiveName(name string) bool {
	return strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".tgz") || strings.HasSuffix(name, ".zip")
}

func findAppBundle(root, goarch string) (string, error) {
	var candidates []string
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() && strings.HasSuffix(strings.ToLower(entry.Name()), ".app") {
			candidates = append(candidates, path)
			return filepath.SkipDir
		}
		return nil
	})
	if len(candidates) == 0 {
		return "", errors.New("no .app bundle was found in the archive")
	}
	for _, candidate := range candidates {
		if strings.Contains(strings.ToLower(candidate), strings.ToLower(goarch)) {
			return candidate, nil
		}
	}
	return candidates[0], nil
}

func findExtractedBinary(root, goarch string) (string, error) {
	best := ""
	bestScore := -1
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			lowerName := strings.ToLower(entry.Name())
			if strings.HasSuffix(lowerName, ".app") || lowerName == "docs" {
				return filepath.SkipDir
			}
			return nil
		}
		name := strings.ToLower(entry.Name())
		if strings.HasSuffix(name, ".md") || strings.HasSuffix(name, ".txt") || strings.HasSuffix(name, ".png") ||
			strings.HasSuffix(name, ".rb") || strings.HasSuffix(name, ".deb") || strings.HasSuffix(name, ".appimage") ||
			strings.HasSuffix(name, ".zip") || strings.HasSuffix(name, ".gz") || strings.HasSuffix(name, ".json") {
			return nil
		}
		if !binaryArchMatches(name, goarch) {
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil
		}
		score := 0
		if strings.Contains(name, "twitchlivenotifier") || strings.Contains(name, "twitch-live-notifier") {
			score += 10
		}
		if info.Mode()&0o111 != 0 {
			score += 3
		}
		if info.Size() > 1<<20 {
			score += 2
		}
		if score > bestScore {
			bestScore = score
			best = path
		}
		return nil
	})
	if best == "" {
		return "", errors.New("no application binary was found in the archive")
	}
	return best, nil
}

func binaryArchMatches(name, goarch string) bool {
	lower := strings.ToLower(name)
	hasARM := strings.Contains(lower, "arm64") || strings.Contains(lower, "aarch64")
	switch strings.ToLower(goarch) {
	case "arm64":
		return !strings.Contains(lower, "amd64") && !strings.Contains(lower, "x64")
	case "amd64":
		return !hasARM
	default:
		return true
	}
}

func extractUpdateArchive(path, destination, name string) error {
	if err := os.MkdirAll(destination, 0o755); err != nil {
		return err
	}
	if strings.HasSuffix(name, ".zip") {
		return extractZip(path, destination)
	}
	return extractTarGz(path, destination)
}

func extractTarGz(path, destination string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		return errors.New("the update archive is not valid gzip")
	}
	defer gzipReader.Close()
	reader := tar.NewReader(gzipReader)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return errors.New("the update archive is not valid tar")
		}
		target, err := safeArchivePath(destination, header.Name)
		if err != nil {
			return err
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(header.Mode) & 0o777
			if mode == 0 {
				mode = 0o644
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, reader); err != nil {
				out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		}
	}
	return nil
}

func extractZip(path, destination string) error {
	reader, err := zip.OpenReader(path)
	if err != nil {
		return errors.New("the update archive is not a valid zip file")
	}
	defer reader.Close()
	for _, file := range reader.File {
		target, err := safeArchivePath(destination, file.Name)
		if err != nil {
			return err
		}
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		input, err := file.Open()
		if err != nil {
			return err
		}
		mode := file.Mode() & 0o777
		if mode == 0 {
			mode = 0o644
		}
		output, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			input.Close()
			return err
		}
		_, copyErr := io.Copy(output, input)
		input.Close()
		output.Close()
		if copyErr != nil {
			return copyErr
		}
	}
	return nil
}

func safeArchivePath(destination, name string) (string, error) {
	clean := filepath.Clean(filepath.FromSlash(name))
	if clean == "." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || clean == ".." {
		return "", errors.New("the update archive contains an unsafe path")
	}
	target := filepath.Join(destination, clean)
	root := filepath.Clean(destination) + string(filepath.Separator)
	if !strings.HasPrefix(filepath.Clean(target)+string(filepath.Separator), root) {
		return "", errors.New("the update archive contains an unsafe path")
	}
	return target, nil
}

type progressWriter struct {
	writer  io.Writer
	written int64
	total   int64
	onWrite func(written, total int64)
}
