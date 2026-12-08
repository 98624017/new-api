package sora

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/abema/go-mp4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mp4Box(name string, contents ...[]byte) []byte {
	payload := bytes.Join(contents, nil)
	header := binary.BigEndian.AppendUint32(nil, uint32(len(payload)+8))
	return append(append(header, name...), payload...)
}

func fixtureBox(t *testing.T, box mp4.IImmutableBox) []byte {
	t.Helper()
	var payload bytes.Buffer
	_, err := mp4.Marshal(&payload, box, mp4.Context{})
	require.NoError(t, err)
	return mp4Box(box.GetType().String(), payload.Bytes())
}

func fixtureTrack(t *testing.T, kind string, clock mp4.Mdhd, table ...[]byte) []byte {
	t.Helper()
	return mp4Box("trak", fixtureMedia(t, kind, clock, table...))
}

func fixtureMedia(t *testing.T, kind string, clock mp4.Mdhd, table ...[]byte) []byte {
	t.Helper()
	return mp4Box("mdia",
		fixtureBox(t, &mp4.Hdlr{HandlerType: [4]byte([]byte(kind))}),
		fixtureBox(t, &clock), mp4Box("minf", mp4Box("stbl", table...)))
}

func fixtureChunkMapping(t *testing.T, samples uint32) []byte {
	t.Helper()
	return fixtureBox(t, &mp4.Stsc{EntryCount: 1, Entries: []mp4.StscEntry{
		{FirstChunk: 1, SamplesPerChunk: samples, SampleDescriptionIndex: 1},
	}})
}

func fixtureChunkOffsets(t *testing.T, offsets ...uint32) []byte {
	t.Helper()
	return fixtureBox(t, &mp4.Stco{EntryCount: uint32(len(offsets)), ChunkOffset: offsets})
}

// 首个 mdat 的负载从字节 8 开始，每个样本占用一个字节。
func referenceMovieMetadata(t *testing.T, millis uint32) []byte {
	t.Helper()
	frames := millis / 40
	movie := mp4Box("moov", fixtureBox(t, &mp4.Mvhd{Timescale: 1000, DurationV0: millis}),
		fixtureTrack(t, "vide", mp4.Mdhd{Timescale: 1000, DurationV0: millis},
			fixtureBox(t, &mp4.Stts{EntryCount: 1, Entries: []mp4.SttsEntry{{SampleCount: frames, SampleDelta: 40}}}),
			fixtureBox(t, &mp4.Stsz{SampleSize: 1, SampleCount: frames}),
			fixtureChunkMapping(t, frames), fixtureChunkOffsets(t, 8)))
	return append(mp4Box("mdat", make([]byte, frames)), movie...)
}

func TestReferenceVideoValidatesCompleteTimingInOneRange(t *testing.T) {
	allowLocalVideoServers(t)
	clock := mp4.Mdhd{Timescale: 1000, DurationV0: 2000}
	movie := fixtureBox(t, &mp4.Mvhd{Timescale: 1000, DurationV0: 2000})
	timing := fixtureBox(t, &mp4.Stts{EntryCount: 1, Entries: []mp4.SttsEntry{{SampleCount: 100, SampleDelta: 40}}})
	sizes := fixtureBox(t, &mp4.Stsz{SampleSize: 1, SampleCount: 100})
	mapping := fixtureChunkMapping(t, 100)
	// 样本位于末个 mdat 内，从 Range 结束后的第一个字节开始。
	offsets := fixtureChunkOffsets(t, testReferenceVideoRangeProbeBytes)
	track := fixtureTrack(t, "vide", clock, timing, sizes, mapping, offsets)
	presentation := mp4.Tkhd{DurationV1: 51}
	presentation.SetVersion(1)
	for _, tc := range []struct {
		name        string
		meta        []byte
		wantSeconds float64
		wantErr     error
	}{
		{name: "complete video timeline", meta: referenceMovieMetadata(t, 4000), wantSeconds: 4},
		{name: "four sampled seconds outweigh two declared", meta: mp4Box("moov", movie, track), wantSeconds: 4},
		{name: "longer media duration", meta: mp4Box("moov", movie, fixtureTrack(t, "vide", mp4.Mdhd{Timescale: 1000, DurationV0: 4800}, timing, sizes, mapping, offsets)), wantSeconds: 4.8},
		{name: "longer movie duration", meta: mp4Box("moov", fixtureBox(t, &mp4.Mvhd{Timescale: 1000, DurationV0: 5000}), track), wantSeconds: 5},
		{name: "track presentation uses the movie clock", meta: mp4Box("moov",
			mp4Box("trak", fixtureBox(t, &presentation), fixtureMedia(t, "vide", clock, timing, sizes, mapping, offsets)),
			fixtureBox(t, &mp4.Mvhd{Timescale: 10, DurationV0: 20})), wantSeconds: 5.1},
		{name: "declared duration exceeds the billing limit", meta: mp4Box("moov", fixtureBox(t, &mp4.Mvhd{Timescale: 1, DurationV0: relaycommon.MaxTaskDurationSeconds + 1}), track), wantErr: errUnverifiedVideoTiming},
		{name: "movie declaration alone", meta: mp4Box("moov", movie), wantErr: errUnverifiedVideoTiming},
		{name: "missing size table", meta: mp4Box("moov", fixtureTrack(t, "vide", clock, timing, mapping, offsets)), wantErr: errUnverifiedVideoTiming},
		{name: "audio only", meta: mp4Box("moov", movie, fixtureTrack(t, "soun", clock)), wantErr: errUnverifiedVideoTiming},
		{name: "fragmented initialization", meta: mp4Box("moov", movie, track, mp4Box("mvex")), wantErr: errUnverifiedVideoTiming},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			file := append(tc.meta, mp4Box("mdat", make([]byte, testReferenceVideoRangeProbeBytes))...)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				assert.Equal(t, fmt.Sprintf("bytes=0-%d", testReferenceVideoRangeProbeBytes-1), r.Header.Get("Range"))
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", testReferenceVideoRangeProbeBytes-1, len(file)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(file[:testReferenceVideoRangeProbeBytes])
			}))
			t.Cleanup(server.Close)
			probe, err := detectReferenceVideoDuration(t.Context(), server.URL)
			assert.EqualValues(t, 1, requests.Load())
			require.ErrorIs(t, err, tc.wantErr)
			if tc.wantErr == nil {
				assert.Equal(t, relaycommon.ReferenceVideoHeaderProbe, probe.Method)
				assert.Equal(t, tc.wantSeconds, probe.DurationSeconds)
			}
		})
	}
}

func TestReferenceVideoRejectsTrailingMovieOrFragment(t *testing.T) {
	fileWithIndex := referenceMovieMetadata(t, 2000)
	movie := fileWithIndex[binary.BigEndian.Uint32(fileWithIndex):] // 越过首个 mdat，取完整 moov。
	prefix := append(fileWithIndex, mp4Box("mdat")...)
	for _, tc := range []struct {
		name string
		box  []byte
	}{
		{"second movie", movie},
		{"movie fragment", mp4Box("moof", mp4Box("mfhd", make([]byte, 8)))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := bytes.Join([][]byte{prefix, tc.box}, nil)
			_, err := parseMP4DurationSeconds(file, int64(len(file)))
			require.ErrorIs(t, err, errUnverifiedVideoTiming)
			_, err = parseMP4DurationSeconds(file[:len(prefix)+8], int64(len(file)))
			require.ErrorIs(t, err, errUnverifiedVideoTiming)
		})
	}
}

func TestReferenceVideoEditListKeepsUntrimmedSampleDuration(t *testing.T) {
	edit := fixtureBox(t, &mp4.Elst{EntryCount: 1, Entries: []mp4.ElstEntry{
		{SegmentDurationV0: 2, MediaTimeV0: 25, MediaRateInteger: 1},
	}})
	// 媒体头未声明时长。轨道只播放其中 2 秒，样本表保留全部 250 帧（25 fps）。
	media := fixtureMedia(t, "vide", mp4.Mdhd{Timescale: 25, DurationV0: math.MaxUint32},
		fixtureBox(t, &mp4.Stts{EntryCount: 1, Entries: []mp4.SttsEntry{{SampleCount: 250, SampleDelta: 1}}}),
		fixtureBox(t, &mp4.Stsz{SampleSize: 1, SampleCount: 250}),
		fixtureChunkMapping(t, 250), fixtureChunkOffsets(t, 8))
	track := mp4Box("trak", fixtureBox(t, &mp4.Tkhd{DurationV0: 2}), mp4Box("edts", edit), media)
	file := append(mp4Box("mdat", make([]byte, 250)), mp4Box("moov", fixtureBox(t, &mp4.Mvhd{Timescale: 1, DurationV0: 2}), track)...)
	seconds, err := parseMP4DurationSeconds(file, int64(len(file)))
	require.NoError(t, err)
	assert.Equal(t, 10.0, seconds)
}

func TestReferenceVideoIncompleteMovieRequiresCheckedFullDownload(t *testing.T) {
	allowLocalVideoServers(t)
	header := fixtureBox(t, &mp4.Mvhd{Timescale: 1000, DurationV0: 2000})
	file := mp4Box("moov", header, mp4Box("free", make([]byte, testReferenceVideoRangeProbeBytes)))
	var ranges, full atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			ranges.Add(1)
		} else {
			full.Add(1)
		}
		http.ServeContent(w, r, "clip.mp4", time.Time{}, bytes.NewReader(file))
	}))
	t.Cleanup(server.Close)
	_, err := detectReferenceVideoDuration(t.Context(), server.URL)
	require.ErrorIs(t, err, errUnverifiedVideoTiming)
	assert.EqualValues(t, 1, ranges.Load())
	assert.EqualValues(t, 1, full.Load())
}

func TestReferenceVideoVariableTimingAndTrackSelection(t *testing.T) {
	clock := mp4.Mdhd{Timescale: 1000, DurationV1: 1520}
	clock.SetVersion(1)
	timing := fixtureBox(t, &mp4.Stts{EntryCount: 2, Entries: []mp4.SttsEntry{
		{SampleCount: 10, SampleDelta: 40}, {SampleCount: 14, SampleDelta: 80},
	}})
	compactSizes := mp4Box("stz2", []byte{0, 0, 0, 0, 0, 0, 0, 4, 0, 0, 0, 24}, bytes.Repeat([]byte{0x12}, 12))
	mapping := fixtureBox(t, &mp4.Stsc{EntryCount: 2, Entries: []mp4.StscEntry{
		{FirstChunk: 1, SamplesPerChunk: 5, SampleDescriptionIndex: 1},
		{FirstChunk: 3, SamplesPerChunk: 14, SampleDescriptionIndex: 1},
	}})
	// 4 位样本大小交替为 1 和 2。三个分块分别占 7、8、21 字节。
	offsets := fixtureBox(t, &mp4.Co64{EntryCount: 3, ChunkOffset: []uint64{8, 15, 23}})
	track := fixtureTrack(t, "vide", clock, timing, compactSizes, mapping, offsets)
	otherVideo := fixtureTrack(t, "vide", mp4.Mdhd{Timescale: 25},
		fixtureBox(t, &mp4.Stts{EntryCount: 1, Entries: []mp4.SttsEntry{{SampleCount: 25, SampleDelta: 1}}}),
		fixtureBox(t, &mp4.Stsz{SampleSize: 1, SampleCount: 25}),
		fixtureChunkMapping(t, 25), fixtureChunkOffsets(t, 52))
	audio := fixtureTrack(t, "soun", mp4.Mdhd{Timescale: 48000, DurationV0: 96000})
	// 电影时钟以十分之一秒计，视频采样时长保留至取整计费前。
	movie := fixtureBox(t, &mp4.Mvhd{Timescale: 10, DurationV0: 15})
	file := bytes.Join([][]byte{
		mp4Box("mdat", make([]byte, 36)), mp4Box("mdat", make([]byte, 25)),
		mp4Box("moov", movie, track, audio, otherVideo),
	}, nil)
	seconds, err := parseMP4DurationSeconds(file, int64(len(file)))
	require.NoError(t, err)
	assert.Equal(t, 1.52, seconds)
}

func TestReferenceVideoRequiresUsableChunkIndex(t *testing.T) {
	timing := fixtureBox(t, &mp4.Stts{EntryCount: 1, Entries: []mp4.SttsEntry{{SampleCount: 3, SampleDelta: 1}}})
	sizes := fixtureBox(t, &mp4.Stsz{SampleCount: 3, EntrySize: []uint32{1, 2, 4}})
	mapping := fixtureChunkMapping(t, 3)
	offsets := fixtureChunkOffsets(t, 8)
	wideOffsets := fixtureBox(t, &mp4.Co64{EntryCount: 1, ChunkOffset: []uint64{8}})
	mediaData := mp4Box("mdat", make([]byte, 7))
	for _, tc := range []struct {
		name    string
		indexes [][]byte
		wantErr error
	}{
		{"chunk exactly fills media payload", [][]byte{mapping, offsets}, nil},
		{"missing sample-to-chunk mapping", [][]byte{offsets}, errUnverifiedVideoTiming},
		{"missing chunk offsets", [][]byte{mapping}, errUnverifiedVideoTiming},
		{"duplicate sample-to-chunk mapping", [][]byte{mapping, mapping, offsets}, errUnverifiedVideoTiming},
		{"conflicting chunk offset tables", [][]byte{mapping, offsets, wideOffsets}, errUnverifiedVideoTiming},
		{"offset entry missing from table", [][]byte{mapping, mp4Box("stco", []byte{0, 0, 0, 0, 0, 0, 0, 1})}, errUnverifiedVideoTiming},
		{"sample count not covered by chunks", [][]byte{fixtureChunkMapping(t, 2), offsets}, errUnverifiedVideoTiming},
		{"chunk starts in box header", [][]byte{mapping, fixtureChunkOffsets(t, 7)}, errUnverifiedVideoTiming},
		{"64-bit offset beyond file", [][]byte{mapping, fixtureBox(t, &mp4.Co64{EntryCount: 1, ChunkOffset: []uint64{1<<32 + 8}})}, errUnverifiedVideoTiming},
		{"last sample extends past media payload", [][]byte{mapping, fixtureChunkOffsets(t, 9)}, errUnverifiedVideoTiming},
	} {
		t.Run(tc.name, func(t *testing.T) {
			table := append([][]byte{timing, sizes}, tc.indexes...)
			track := fixtureTrack(t, "vide", mp4.Mdhd{Timescale: 1}, table...)
			file := append(mediaData, mp4Box("moov", track)...)
			seconds, err := parseMP4DurationSeconds(file, int64(len(file)))
			require.ErrorIs(t, err, tc.wantErr)
			if tc.wantErr == nil {
				assert.Equal(t, 3.0, seconds)
			}
		})
	}
}

func TestReferenceVideoRejectsUnverifiableSampleRuns(t *testing.T) {
	const timescale = 1000
	for _, tc := range []struct {
		name  string
		count uint32
		runs  []mp4.SttsEntry
	}{
		{"frame counts disagree", 21, []mp4.SttsEntry{{SampleCount: 20, SampleDelta: 40}}},
		{"zero sample delta", 21, []mp4.SttsEntry{{SampleCount: 20, SampleDelta: 40}, {SampleCount: 1}}},
		{"duration exceeds limit across runs", 2, []mp4.SttsEntry{{SampleCount: 1, SampleDelta: relaycommon.MaxTaskDurationSeconds * timescale}, {SampleCount: 1, SampleDelta: 1}}},
		{"oversized count and delta", math.MaxUint32, []mp4.SttsEntry{{SampleCount: math.MaxUint32, SampleDelta: math.MaxUint32}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const sampleOffset = testReferenceVideoRangeProbeBytes
			track := fixtureTrack(t, "vide", mp4.Mdhd{Timescale: timescale},
				fixtureBox(t, &mp4.Stts{EntryCount: uint32(len(tc.runs)), Entries: tc.runs}),
				fixtureBox(t, &mp4.Stsz{SampleSize: 1, SampleCount: tc.count}),
				fixtureChunkMapping(t, tc.count), fixtureChunkOffsets(t, sampleOffset))
			movie := mp4Box("moov", track)
			// 只需提供末个 mdat 的 64 位盒头就能校验包括超大样本数的时间表。
			fileSize := int64(sampleOffset) + int64(tc.count)
			prefix := append(binary.BigEndian.AppendUint32(movie, 1), "mdat"...)
			prefix = binary.BigEndian.AppendUint64(prefix, uint64(fileSize)-uint64(len(movie)))
			_, err := parseMP4DurationSeconds(prefix, fileSize)
			require.ErrorIs(t, err, errUnverifiedVideoTiming)
		})
	}
}
