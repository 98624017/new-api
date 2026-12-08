package sora

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

var (
	errUnverifiedVideoTiming = errors.New("cannot verify MP4/MOV video timing")
	errReferenceVideoTooLong = fmt.Errorf("%w: duration exceeds %d seconds", errUnverifiedVideoTiming, relaycommon.MaxTaskDurationSeconds)
)

// mp4Boxes 只遍历已读入的字节。按父盒边界切片，避免按媒体声明的样本数分配内存。
type mp4Boxes []byte

type mp4BoxHeader struct {
	kind       [4]byte
	size       uint64
	headerSize uint64
}

// remaining 是到父盒或文件末尾的字节数。Range 首段可以只包含盒头。
func (data mp4Boxes) header(remaining uint64) (mp4BoxHeader, error) {
	if len(data) < 8 {
		return mp4BoxHeader{}, io.ErrUnexpectedEOF
	}
	header := mp4BoxHeader{kind: [4]byte(data[4:8]), size: uint64(binary.BigEndian.Uint32(data)), headerSize: 8}
	switch header.size {
	case 0:
		header.size = remaining
	case 1:
		header.headerSize = 16
		if len(data) < 16 {
			return mp4BoxHeader{}, io.ErrUnexpectedEOF
		}
		header.size = binary.BigEndian.Uint64(data[8:16])
	}
	if header.size < header.headerSize || header.size > remaining {
		return mp4BoxHeader{}, errUnverifiedVideoTiming
	}
	return header, nil
}

func (boxes *mp4Boxes) next() (mp4BoxHeader, mp4Boxes, error) {
	data := *boxes
	header, err := data.header(uint64(len(data)))
	if err != nil {
		return mp4BoxHeader{}, nil, err
	}
	*boxes = data[header.size:]
	return header, data[header.headerSize:header.size], nil
}

// 可选盒缺省时返回 nil，结构损坏或同一路径重复时返回错误。
func (boxes mp4Boxes) child(path ...string) (mp4Boxes, error) {
	for _, kind := range path {
		var match mp4Boxes
		for len(boxes) > 0 {
			box, payload, err := boxes.next()
			if err != nil {
				return nil, err
			}
			if string(box.kind[:]) == kind {
				if match != nil {
					return nil, errUnverifiedVideoTiming
				}
				match = payload
			}
		}
		if match == nil {
			return nil, nil
		}
		boxes = match
	}
	return boxes, nil
}

func parseMP4DurationSeconds(data []byte, fileSize int64) (float64, error) {
	if fileSize < int64(len(data)) {
		return 0, errUnverifiedVideoTiming
	}
	var movie mp4Boxes
	var media []mp4MediaRange
	for offset := int64(0); offset < fileSize; {
		boxes := mp4Boxes(data[offset:])
		remaining := uint64(fileSize - offset)
		box, err := boxes.header(remaining)
		if err != nil {
			return 0, err
		}
		kind := string(box.kind[:])
		if kind == "moof" || (kind == "moov" && movie != nil) {
			return 0, errUnverifiedVideoTiming
		}
		if kind == "mdat" && box.size > box.headerSize {
			media = append(media, mp4MediaRange{start: uint64(offset) + box.headerSize, end: uint64(offset) + box.size})
		}
		if box.size > uint64(len(boxes)) {
			// 最后一个媒体数据盒从首段延伸至已知文件末尾，后面不可能再有顶层盒。
			if kind == "mdat" && box.size == remaining && movie != nil {
				break
			}
			return 0, io.ErrUnexpectedEOF
		}
		if kind == "moov" {
			movie = boxes[box.headerSize:box.size]
		}
		offset += int64(box.size)
	}
	if movie == nil {
		return 0, errUnverifiedVideoTiming
	}
	return movieVideoSeconds(movie, media)
}

func movieVideoSeconds(movie mp4Boxes, media []mp4MediaRange) (float64, error) {
	movieHeader, err := movie.child("mvhd")
	if err != nil {
		return 0, errUnverifiedVideoTiming
	}
	var movieScale uint32
	var declared float64
	if movieHeader != nil {
		movieScale, declared, err = mp4Clock(movieHeader)
		if err != nil {
			return 0, errUnverifiedVideoTiming
		}
	}
	var longest float64
	for len(movie) > 0 {
		box, payload, err := movie.next()
		if err != nil {
			return 0, errUnverifiedVideoTiming
		}
		switch string(box.kind[:]) {
		case "mvex":
			return 0, errUnverifiedVideoTiming
		case "trak":
			seconds, err := trackVideoSeconds(payload, movieScale, media)
			if errors.Is(err, errReferenceVideoTooLong) {
				return 0, err
			}
			if err != nil {
				return 0, errUnverifiedVideoTiming
			}
			longest = max(longest, seconds)
		}
	}
	if longest == 0 {
		return 0, errUnverifiedVideoTiming
	}
	if max(longest, declared) > relaycommon.MaxTaskDurationSeconds {
		return 0, errReferenceVideoTooLong
	}
	return max(longest, declared), nil
}

func trackVideoSeconds(track mp4Boxes, movieScale uint32, mediaRanges []mp4MediaRange) (float64, error) {
	media, err := track.child("mdia")
	if err != nil {
		return 0, err
	}
	handler, err := media.child("hdlr")
	if err != nil || len(handler) < 12 {
		return 0, errUnverifiedVideoTiming
	}
	if string(handler[8:12]) != "vide" {
		return 0, nil
	}
	header, err := media.child("mdhd")
	if err != nil {
		return 0, err
	}
	scale, declared, err := mp4Clock(header)
	if err != nil {
		return 0, err
	}
	table, err := media.child("minf", "stbl")
	if err != nil {
		return 0, err
	}
	sampled, err := sampleTableSeconds(table, scale, mediaRanges)
	if err != nil {
		return 0, err
	}
	presentation, err := track.child("tkhd")
	if err != nil {
		return 0, err
	}
	if presentation != nil && movieScale != 0 {
		// tkhd 在时长前存放 track_ID 和保留字段，时长使用电影时钟。
		const trackIDAndReservedBytes = 8
		_, ticks, err := mp4HeaderTiming(presentation, trackIDAndReservedBytes)
		if err != nil {
			return 0, err
		}
		declared = max(declared, float64(ticks)/float64(movieScale))
	}
	return max(sampled, declared), nil
}

func mp4Clock(header []byte) (uint32, float64, error) {
	// mvhd 和 mdhd 在时长前存放 timescale。
	const timescaleBytes = 4
	timescale, ticks, err := mp4HeaderTiming(header, timescaleBytes)
	if err != nil {
		return 0, 0, err
	}
	scale := binary.BigEndian.Uint32(timescale)
	if scale == 0 {
		return 0, 0, errUnverifiedVideoTiming
	}
	return scale, float64(ticks) / float64(scale), nil
}

// 创建和修改时间之后才是各盒特有的字段和时长。时长全 1 表示未声明。
func mp4HeaderTiming(header []byte, fieldsBeforeDuration int) ([]byte, uint64, error) {
	if len(header) == 0 || header[0] > 1 {
		return nil, 0, errUnverifiedVideoTiming
	}
	timeBytes := 4
	if header[0] == 1 {
		timeBytes = 8
	}
	const versionAndFlagsBytes = 4
	start := versionAndFlagsBytes + 2*timeBytes
	end := start + fieldsBeforeDuration
	if len(header) < end+timeBytes {
		return nil, 0, errUnverifiedVideoTiming
	}
	if timeBytes == 4 {
		ticks := binary.BigEndian.Uint32(header[end:])
		if ticks == math.MaxUint32 {
			ticks = 0
		}
		return header[start:end], uint64(ticks), nil
	}
	ticks := binary.BigEndian.Uint64(header[end:])
	if ticks == math.MaxUint64 {
		ticks = 0
	}
	return header[start:end], ticks, nil
}
