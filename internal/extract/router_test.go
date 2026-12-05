package extract

import "testing"

func TestDecideRoute(t *testing.T) {
	cases := []struct {
		name string
		in   RouteInput
		want RouteKind
	}{
		{
			name: "missing volume circuit breaks",
			in:   RouteInput{Filename: "a.part1.rar", IsSplitVolume: true, MissingVolumeReason: "缺少 part2"},
			want: RouteSkipMissingVolume,
		},
		{
			name: "split volume goes local 7zz",
			in:   RouteInput{Filename: "a.part1.rar", SizeBytes: 1024, IsSplitVolume: true},
			want: RouteLocal7zz,
		},
		{
			name: "over 20GB goes local 7zz",
			in:   RouteInput{Filename: "big.7z", SizeBytes: Cloud115MaxArchiveBytes + 1},
			want: RouteLocal7zz,
		},
		{
			name: "too many passwords goes local 7zz",
			in:   RouteInput{Filename: "locked.rar", SizeBytes: 1024, PasswordCandidates: 10},
			want: RouteLocal7zz,
		},
		{
			name: "zip with direct url peeks first",
			in:   RouteInput{Filename: "pack.zip", SizeBytes: 500 * 1024 * 1024, HasDirectURL: true},
			want: RouteZipRangePeek,
		},
		{
			name: "peeked clean zip goes cloud 115",
			in:   RouteInput{Filename: "pack.zip", SizeBytes: 500 * 1024 * 1024, HasDirectURL: true, ZipAlreadyPeeked: true},
			want: RouteCloud115,
		},
		{
			name: "standard rar goes cloud 115",
			in:   RouteInput{Filename: "pack.rar", SizeBytes: 2 * 1024 * 1024 * 1024, PasswordCandidates: 2},
			want: RouteCloud115,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DecideRoute(tc.in)
			if got.Route != tc.want {
				t.Fatalf("got %s (%s), want %s", got.Route, got.Reason, tc.want)
			}
		})
	}
}
