package voice

import "testing"

func TestPlaybackCandidatesPreferNativeThenFFPlay(t *testing.T) {
	darwin := playbackCandidates("darwin", "")
	if len(darwin) < 2 || darwin[0].backend != PlaybackAFPlay || darwin[1].backend != PlaybackFFPlay {
		t.Fatalf("darwin candidates = %#v", darwin)
	}

	linux := playbackCandidates("linux", "")
	if len(linux) < 3 || linux[0].backend != PlaybackPAPlay || linux[1].backend != PlaybackAPLay || linux[2].backend != PlaybackFFPlay {
		t.Fatalf("linux candidates = %#v", linux)
	}
}

func TestPlaybackCandidatesCanSelectBackend(t *testing.T) {
	candidates := playbackCandidates("darwin", PlaybackFFPlay)
	if len(candidates) != 1 || candidates[0].backend != PlaybackFFPlay {
		t.Fatalf("candidates = %#v, want ffplay only", candidates)
	}
}

func TestPlaybackArgs(t *testing.T) {
	if got := singlePathArg("/tmp/a.wav"); len(got) != 1 || got[0] != "/tmp/a.wav" {
		t.Fatalf("singlePathArg = %#v", got)
	}
	ffplay := ffplayArgs("/tmp/a.wav")
	if len(ffplay) == 0 || ffplay[len(ffplay)-1] != "/tmp/a.wav" {
		t.Fatalf("ffplayArgs = %#v", ffplay)
	}
	powershell := powershellPlaybackArgs(`C:\tmp\a.wav`)
	if len(powershell) != 3 || powershell[0] != "-NoProfile" {
		t.Fatalf("powershellPlaybackArgs = %#v", powershell)
	}
}
