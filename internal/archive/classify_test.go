package archive

import "testing"

func TestClassifyOpticalDiscAtomic(t *testing.T) {
	plan := ClassifyBundle([]BundleEntry{
		{RelPath: "Movie/BDMV/index.bdmv"},
		{RelPath: "Movie/BDMV/STREAM/00001.m2ts"},
	}, ClassifyOptions{})
	if plan.Kind != BundleOpticalDisc || !plan.Atomic {
		t.Fatalf("expected atomic optical disc, got %+v", plan)
	}
}

func TestClassifyPhotoSetDefaultAtomicAndOptionalSplit(t *testing.T) {
	entries := []BundleEntry{
		{RelPath: "图片/001.jpg"},
		{RelPath: "图片/002.jpg"},
		{RelPath: "图片/003.jpg"},
		{RelPath: "图片/004.jpg"},
		{RelPath: "图片/005.jpg"},
		{RelPath: "视频/花絮.mp4"},
	}

	atomicPlan := ClassifyBundle(entries, ClassifyOptions{SplitPhotoSet: false})
	if atomicPlan.Kind != BundlePhotoSet || !atomicPlan.Atomic {
		t.Fatalf("expected atomic photo set by default, got %+v", atomicPlan)
	}

	splitPlan := ClassifyBundle(entries, ClassifyOptions{SplitPhotoSet: true})
	if splitPlan.Kind != BundlePhotoSet || splitPlan.Atomic {
		t.Fatalf("expected splittable photo set when opted in, got %+v", splitPlan)
	}
}

func TestClassifySingleVideoWithSidecarSubtitles(t *testing.T) {
	plan := ClassifyBundle([]BundleEntry{
		{RelPath: "Show.S01E01.mkv"},
		{RelPath: "Show.S01E01.zh.srt"},
		{RelPath: "Show.S01E01.nfo"},
		{RelPath: "poster.jpg"},
	}, ClassifyOptions{})
	if plan.Kind != BundleSingleVideo || plan.Atomic {
		t.Fatalf("expected single video, got %+v", plan)
	}
	if len(plan.Sidecars) != 1 || len(plan.Sidecars[0].Sidecars) != 2 {
		t.Fatalf("expected 2 bound sidecars, got %+v", plan.Sidecars)
	}
}
