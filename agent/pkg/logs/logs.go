package logs

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/agent/pkg/logger"
)

func GetLogs(path string, positions []Position, isErrorLog bool, includeCompressed bool) (LogResult, error) {
	return GetLogsWithLimit(path, positions, isErrorLog, includeCompressed, 1000)
}

func GetLogsWithLimit(path string, positions []Position, isErrorLog bool, includeCompressed bool, tailLines int) (LogResult, error) {
	if paths := SplitPaths(path); len(paths) > 1 {
		return getListLogsWithLimit(paths, positions, tailLines)
	}
	fileInfo, err := os.Stat(path)
	if err != nil {
		return LogResult{}, fmt.Errorf("path error: %w", err)
	}

	if tailLines <= 0 {
		tailLines = 1000
	}

	var result LogResult
	if fileInfo.IsDir() {
		result, err = getDirectoryLogsWithLimit(path, positions, isErrorLog, includeCompressed, tailLines)
	} else {
		singlePos := int64(0)
		if len(positions) > 0 {
			singlePos = positions[0].Position
		}
		result, err = getLogWithLimit(path, singlePos, tailLines)
	}

	return result, err
}

// getListLogsWithLimit reads each file of a comma-separated
// TRAEFIK_LOG_DASHBOARD_ACCESS_PATH. Positions are keyed by the file's full
// path; a file without one is read from its last tailLines lines.
func getListLogsWithLimit(paths []string, positions []Position, tailLines int) (LogResult, error) {
	posMap := make(map[string]int64, len(positions))
	for _, pos := range positions {
		if pos.Filename != "" {
			posMap[pos.Filename] = pos.Position
		}
	}
	result := LogResult{Logs: []*TraefikLog{}, Positions: make([]Position, 0, len(paths))}
	for _, p := range paths {
		position, ok := posMap[p]
		if !ok {
			position = -1
		}
		r, err := getLogWithLimit(p, position, tailLines)
		if err != nil {
			logger.Log.Printf("Error reading log file %s: %v", filepath.Base(p), err)
			continue
		}
		result.Logs = append(result.Logs, r.Logs...)
		if len(r.Positions) > 0 {
			result.Positions = append(result.Positions, Position{Position: r.Positions[0].Position, Filename: p})
		}
	}
	return result, nil
}

func GetLog(filePath string, position int64) (LogResult, error) {
	return getLogWithLimit(filePath, position, 1000)
}

func getLogWithLimit(filePath string, position int64, tailLines int) (LogResult, error) {
	if _, err := os.Stat(filePath); os.IsNotExist(err) {
		logger.Log.Println("File not found")
		return LogResult{}, fmt.Errorf("file not found: %s", filePath)
	}

	var result LogResult
	var err error

	if strings.HasSuffix(filePath, ".gz") {
		result, err = readCompressedLogFile(filePath)
		if err != nil {
			return LogResult{}, fmt.Errorf("error reading compressed log file: %w", err)
		}
	} else {
		result, err = readLogFile(filePath, position, tailLines)
		if err != nil {
			return LogResult{}, fmt.Errorf("error reading log file: %w", err)
		}
	}

	return result, nil
}

func readLogFile(filePath string, position int64, tailLines int) (LogResult, error) {
	fileInfo, err := os.Stat(filePath)
	if err != nil {
		return LogResult{}, err
	}

	fileSize := fileInfo.Size()

	// If position is -1, start from end of file (tail mode)
	if position == -1 {
		return tailLogFile(filePath, tailLines)
	}

	// If position >= fileSize, no new logs
	if position >= fileSize {
		return LogResult{
			Logs:      []*TraefikLog{},
			Positions: []Position{{Position: fileSize}},
		}, nil
	}

	file, err := os.Open(filePath)
	if err != nil {
		return LogResult{}, err
	}
	defer file.Close()

	_, err = file.Seek(position, 0)
	if err != nil {
		return LogResult{}, err
	}

	parsedLogs, next, skipped, err := readLines(file, position, nil)
	if err != nil {
		return LogResult{}, err
	}
	warnOversized(filePath, skipped, position, next)

	// The position is where the next read starts: after the last complete
	// line, so an incomplete last line is read again once it is complete.
	return LogResult{
		Logs:      parsedLogs,
		Positions: []Position{{Position: next}},
	}, nil
}

// readLines parses every complete line of r, whose first byte is at offset.
// keep, when set, decides per line whether to go on; a line it refuses is
// not consumed. It returns the records and the offset after the last line
// consumed.
func readLines(r io.Reader, offset int64, keep func(Line) bool) ([]*TraefikLog, int64, int, error) {
	parsedLogs := make([]*TraefikLog, 0, 256)
	lr := NewLineReader(r, offset, 0)
	for {
		line, err := lr.Next()
		if errors.Is(err, io.EOF) {
			return parsedLogs, lr.Committed(), lr.Oversized, nil
		}
		if err != nil {
			return parsedLogs, lr.Committed(), lr.Oversized, err
		}
		if keep != nil && !keep(line) {
			return parsedLogs, line.Offset, lr.Oversized, nil
		}
		if parsed, parseErr := ParseTraefikLog(line.Text); parseErr == nil && parsed != nil {
			parsedLogs = append(parsedLogs, parsed)
		}
	}
}

// warnOversized logs lines skipped for length, with the file and the byte
// range read, never the lines themselves.
func warnOversized(filePath string, skipped int, from, to int64) {
	if skipped > 0 {
		logger.Warnf("skipped %d log line(s) longer than %d bytes in %s between offsets %d and %d",
			skipped, MaxLineBytes(), filepath.Base(filePath), from, to)
	}
}

// StreamFromPosition reads new lines from a file starting at position and emits in batches.
// It stops on context cancellation or EOF without new data and returns the latest position.
//
// With a comma-separated list it reads the first file that exists; reading
// every file and following rotation is the Follower's job. A file shorter
// than position was truncated, so it is read again from its start instead
// of jumping to its new end.
func StreamFromPosition(ctx context.Context, filePath string, position int64, batchLines int, maxBytes int) (logs []*TraefikLog, nextPos int64, err error) {
	filePath = firstFile(filePath)
	fileInfo, err := os.Stat(filePath)
	if err != nil {
		return nil, position, err
	}

	if position > fileInfo.Size() {
		position = 0
	}
	// No new data
	if position >= fileInfo.Size() {
		return []*TraefikLog{}, fileInfo.Size(), nil
	}

	f, err := os.Open(filePath)
	if err != nil {
		return nil, position, err
	}
	defer f.Close()

	if position > 0 {
		if _, err := f.Seek(position, io.SeekStart); err != nil {
			return nil, position, err
		}
	}

	if batchLines <= 0 {
		batchLines = 400
	}
	if maxBytes <= 0 {
		maxBytes = 512 * 1024
	}

	bytesUsed := 0
	count := 0
	var ctxErr error
	logs, nextPos, skipped, err := readLines(f, position, func(line Line) bool {
		if ctxErr = ctx.Err(); ctxErr != nil {
			return false
		}
		if line.Text == "" {
			return true
		}
		entrySize := len(line.Text) + 1
		// Stop before a line that would go past a limit; the caller reads it
		// next time from the returned position.
		if count >= batchLines || (count > 0 && bytesUsed+entrySize > maxBytes) {
			return false
		}
		count++
		bytesUsed += entrySize
		return true
	})
	warnOversized(filePath, skipped, position, nextPos)
	if err == nil {
		err = ctxErr
	}
	return logs, nextPos, err
}

// tailLogFile reads the last N lines from a file
// PERFORMANCE FIX: Avoid O(n²) prepending by collecting in reverse order and reversing once
func tailLogFile(filePath string, numLines int) (LogResult, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return LogResult{}, err
	}
	defer file.Close()

	fileInfo, err := file.Stat()
	if err != nil {
		return LogResult{}, err
	}

	fileSize := fileInfo.Size()

	// Pre-allocate slice with capacity to avoid reallocations
	rawLines := make([]string, 0, numLines)
	var offset int64 = 0
	bufferSize := int64(8192)

	for offset < fileSize && len(rawLines) < numLines {
		// Calculate read position
		readSize := bufferSize
		if offset+bufferSize > fileSize {
			readSize = fileSize - offset
		}

		startPos := fileSize - offset - readSize
		if startPos < 0 {
			startPos = 0
			readSize = fileSize - offset
		}

		// Read chunk
		buffer := make([]byte, readSize)
		_, err := file.ReadAt(buffer, startPos)
		if err != nil && err != io.EOF {
			break
		}

		// Split into lines (reading backwards)
		lines := strings.Split(string(buffer), "\n")

		// PERFORMANCE FIX: Collect lines in reverse order, then reverse once at the end
		// instead of prepending each line (which causes O(n²) allocations)
		for i := len(lines) - 1; i >= 0; i-- {
			if lines[i] != "" {
				rawLines = append(rawLines, lines[i])
				if len(rawLines) >= numLines {
					break
				}
			}
		}

		offset += readSize
		if startPos == 0 {
			break
		}
	}

	// Reverse the slice once (O(n) instead of O(n²))
	for i, j := 0, len(rawLines)-1; i < j; i, j = i+1, j-1 {
		rawLines[i], rawLines[j] = rawLines[j], rawLines[i]
	}

	// Trim to exact number of lines requested
	if len(rawLines) > numLines {
		rawLines = rawLines[len(rawLines)-numLines:]
	}

	// Parse raw lines into structured logs
	parsedLogs := make([]*TraefikLog, 0, len(rawLines))
	for _, line := range rawLines {
		parsed, parseErr := ParseTraefikLog(line)
		if parseErr == nil && parsed != nil {
			parsedLogs = append(parsedLogs, parsed)
		}
	}

	return LogResult{
		Logs:      parsedLogs,
		Positions: []Position{{Position: fileSize}},
	}, nil
}

// GetRecentLogs gets only logs newer than specified timestamp
func GetRecentLogs(path string, since time.Time) (LogResult, error) {
	fileInfo, err := os.Stat(path)
	if err != nil {
		return LogResult{}, fmt.Errorf("path error: %w", err)
	}

	if fileInfo.IsDir() {
		return GetRecentDirectoryLogs(path, since)
	}

	// For single file, read all and filter by time
	result, err := GetLog(path, 0)
	if err != nil {
		return result, err
	}

	// Filter logs by timestamp — now that logs are parsed, we can compare directly
	filteredLogs := make([]*TraefikLog, 0, len(result.Logs))
	for _, log := range result.Logs {
		if !log.StartUTC.IsZero() && !log.StartUTC.Before(since) {
			filteredLogs = append(filteredLogs, log)
		}
	}

	result.Logs = filteredLogs
	return result, nil
}

func GetRecentDirectoryLogs(dirPath string, since time.Time) (LogResult, error) {
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return LogResult{}, fmt.Errorf("failed to read directory: %w", err)
	}

	// PERFORMANCE FIX: Pre-allocate with estimated capacity
	allLogs := make([]*TraefikLog, 0, 1000)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}

		info, err := entry.Info()
		if err != nil {
			continue
		}

		// Skip old files
		if info.ModTime().Before(since) {
			continue
		}

		fileName := entry.Name()
		if strings.HasSuffix(fileName, ".log") {
			fullPath := filepath.Join(dirPath, fileName)
			result, err := GetLog(fullPath, 0)
			if err != nil {
				logger.Log.Printf("Error reading log file %s: %v", fileName, err)
				continue
			}
			allLogs = append(allLogs, result.Logs...)
		}
	}

	return LogResult{
		Logs:      allLogs,
		Positions: []Position{},
	}, nil
}

func readCompressedLogFile(filePath string) (LogResult, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return LogResult{}, err
	}
	defer file.Close()

	gzReader, err := gzip.NewReader(file)
	if err != nil {
		return LogResult{}, err
	}
	defer gzReader.Close()

	parsedLogs, end, skipped, err := readLines(gzReader, 0, nil)
	if err != nil {
		return LogResult{}, err
	}
	warnOversized(filePath, skipped, 0, end)

	return LogResult{
		Logs:      parsedLogs,
		Positions: []Position{{Position: 0}},
	}, nil
}

func GetDirectoryLogs(dirPath string, positions []Position, isErrorLog bool, includeCompressed bool) (LogResult, error) {
	return getDirectoryLogsWithLimit(dirPath, positions, isErrorLog, includeCompressed, 1000)
}

func getDirectoryLogsWithLimit(dirPath string, positions []Position, isErrorLog bool, includeCompressed bool, tailLines int) (LogResult, error) {
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return LogResult{}, fmt.Errorf("failed to read directory: %w", err)
	}

	var logFiles []string
	for _, entry := range entries {
		fileName := entry.Name()
		isLogFile := strings.HasSuffix(fileName, ".log")
		isGzipFile := strings.HasSuffix(fileName, ".gz")

		if (isLogFile || (isGzipFile && includeCompressed)) &&
			(isErrorLog && strings.Contains(fileName, "error") || !isErrorLog && !strings.Contains(fileName, "error")) {
			logFiles = append(logFiles, fileName)
		}
	}

	// PERFORMANCE FIX: Use sort.Strings (O(n log n)) instead of bubble sort (O(n²))
	sort.Strings(logFiles)

	if len(logFiles) == 0 {
		return LogResult{Logs: []*TraefikLog{}, Positions: []Position{}}, nil
	}

	posMap := make(map[string]int64)
	for _, pos := range positions {
		if pos.Filename != "" {
			posMap[pos.Filename] = pos.Position
		}
	}

	// PERFORMANCE FIX: Pre-allocate slices with estimated capacity
	allLogs := make([]*TraefikLog, 0, 1000)
	newPositions := make([]Position, 0, len(logFiles))

	// If no positions provided, read last file with tail mode
	if len(positions) == 0 && len(logFiles) > 0 {
		lastFile := logFiles[len(logFiles)-1]
		fullPath := filepath.Join(dirPath, lastFile)
		result, err := tailLogFile(fullPath, tailLines)
		if err == nil {
			return result, nil
		}
	}

	for _, fileName := range logFiles {
		fullPath := filepath.Join(dirPath, fileName)
		position := posMap[fileName]

		result, err := getLogWithLimit(fullPath, position, tailLines)
		if err != nil {
			logger.Log.Printf("Error reading log file %s: %v", fileName, err)
			continue
		}

		allLogs = append(allLogs, result.Logs...)

		if len(result.Positions) > 0 {
			newPos := result.Positions[0]
			newPos.Filename = fileName
			newPositions = append(newPositions, newPos)
		}
	}

	return LogResult{
		Logs:      allLogs,
		Positions: newPositions,
	}, nil
}

// GetLogSizes analyzes log files and returns their sizes
func GetLogSizes(path string) (*LogSizesResult, error) {
	if paths := SplitPaths(path); len(paths) > 1 {
		total := &LogSizesResult{}
		for _, p := range paths {
			r, err := GetLogSizes(p)
			if err != nil {
				continue
			}
			total.Files = append(total.Files, r.Files...)
			total.Summary.TotalSize += r.Summary.TotalSize
			total.Summary.LogFilesSize += r.Summary.LogFilesSize
			total.Summary.CompressedFilesSize += r.Summary.CompressedFilesSize
			total.Summary.TotalFiles += r.Summary.TotalFiles
			total.Summary.LogFilesCount += r.Summary.LogFilesCount
			total.Summary.CompressedFilesCount += r.Summary.CompressedFilesCount
		}
		return total, nil
	}
	fileInfo, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("path error: %w", err)
	}

	var files []LogFileSize
	var summary LogFilesSummary

	// If it's a directory, analyze all files in it
	if fileInfo.IsDir() {
		entries, err := os.ReadDir(path)
		if err != nil {
			return nil, fmt.Errorf("failed to read directory: %w", err)
		}

		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}

			info, err := entry.Info()
			if err != nil {
				continue
			}

			fileName := entry.Name()
			fileSize := info.Size()
			extension := filepath.Ext(fileName)

			// Track file
			files = append(files, LogFileSize{
				Name:      fileName,
				Size:      fileSize,
				Extension: extension,
			})

			// Update summary
			summary.TotalSize += fileSize
			summary.TotalFiles++

			if extension == ".log" {
				summary.LogFilesSize += fileSize
				summary.LogFilesCount++
			} else if extension == ".gz" {
				summary.CompressedFilesSize += fileSize
				summary.CompressedFilesCount++
			}
		}
	} else {
		// Single file
		fileName := filepath.Base(path)
		fileSize := fileInfo.Size()
		extension := filepath.Ext(fileName)

		files = append(files, LogFileSize{
			Name:      fileName,
			Size:      fileSize,
			Extension: extension,
		})

		summary.TotalSize = fileSize
		summary.TotalFiles = 1

		if extension == ".log" {
			summary.LogFilesSize = fileSize
			summary.LogFilesCount = 1
		} else if extension == ".gz" {
			summary.CompressedFilesSize = fileSize
			summary.CompressedFilesCount = 1
		}
	}

	return &LogSizesResult{
		Files:   files,
		Summary: summary,
	}, nil
}
