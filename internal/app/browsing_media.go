package app

import (
	"context"
	"time"

	"github.com/Bowl42/vandra/internal/app/browser"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const (
	// mediaWait is how long a page's asking for a microphone or camera
	// waits to be answered.
	mediaWait = time.Minute
	// maxMediaFile bounds a file played as a microphone or camera.
	maxMediaFile = 16 << 20
)

// mediaFile is a file played as a page's microphone or camera.
type mediaFile struct {
	kind string
	data []byte
	// done says all of it has come.
	done bool
}

// tabMedia is a page's microphone and camera; under the tab's mu.
type tabMedia struct {
	// ask is the page's asking, until answered.
	ask   *apppb.BrowserMedia
	timer *time.Timer
	// from is the viewer whose devices the page has, audio or video.
	from         *viewer
	audio, video bool
	// files are an agent's, played to the page in place of a viewer's
	// devices: [0] the microphone, [1] the camera.
	files [2]*mediaFile
	// sent are files viewers sent, by viewer.
	sent map[*viewer]*[2]*mediaFile
}

func kindIndex(video bool) int {
	if video {
		return 1
	}
	return 0
}

// mediaScreen is the page's media as viewer v has them; under t.mu.
func (t *tab) mediaScreen(v *viewer) *apppb.BrowserScreen {
	m := &apppb.BrowserMedia{}
	if a := t.media.ask; a != nil {
		m.Ask, m.AskAudio, m.AskVideo = a.GetAsk(), a.GetAskAudio(), a.GetAskVideo()
	}
	if t.media.from == v {
		m.SendAudio, m.SendVideo = t.media.audio, t.media.video
	}
	return &apppb.BrowserScreen{Kind: &apppb.BrowserScreen_Media{Media: m}}
}

// showMedia tells every viewer the page's media as they have them; under
// t.mu.
func (t *tab) showMedia() {
	for v := range t.viewers {
		v.put("media", t.mediaScreen(v))
	}
}

// mediaAsked takes the page's asking: answered at once with an agent's
// files where they are all it asks for, or else by a viewer.
func (t *tab) mediaAsked(s browser.Seen) {
	t.mu.Lock()
	audio, video := t.media.files[0], t.media.files[1]
	if (!s.Audio || audio != nil) && (!s.Video || video != nil) {
		t.mu.Unlock()
		go t.answerWithFiles(s.Ask, s.Audio, s.Video, audio, video)
		return
	}
	if old := t.media.ask; old != nil {
		t.media.timer.Stop()
		go t.refuseMedia(old.GetAsk())
	}
	ask := &apppb.BrowserMedia{Ask: s.Ask, AskAudio: s.Audio, AskVideo: s.Video}
	t.media.ask = ask
	t.media.timer = time.AfterFunc(mediaWait, func() {
		t.mu.Lock()
		waited := t.media.ask == ask
		if waited {
			t.media.ask = nil
			t.showMedia()
		}
		t.mu.Unlock()
		if waited {
			t.refuseMedia(ask.GetAsk())
		}
	})
	t.showMedia()
	t.mu.Unlock()
}

func (t *tab) refuseMedia(ask string) {
	ctx, cancel := context.WithTimeout(context.Background(), browserCall)
	defer cancel()
	_ = t.page.AnswerMedia(ctx, ask, browser.MediaNone, browser.MediaNone, "NotAllowedError")
}

// answerWithFiles plays files to the page as what it asked for.
func (t *tab) answerWithFiles(ask string, audio, video bool, af, vf *mediaFile) {
	ctx, cancel := context.WithTimeout(context.Background(), browserCall)
	defer cancel()
	sources := [2]browser.MediaSource{}
	for i, f := range []*mediaFile{af, vf} {
		if !([]bool{audio, video}[i]) {
			continue
		}
		if err := t.page.LoadMedia(ctx, i == 1, f.kind, f.data); err != nil {
			_ = t.page.AnswerMedia(ctx, ask, browser.MediaNone, browser.MediaNone, "NotReadableError")
			return
		}
		sources[i] = browser.MediaFile
	}
	_ = t.page.AnswerMedia(ctx, ask, sources[0], sources[1], "")
}

// mediaAnswer takes viewer v's answer to the page's asking: its devices,
// files it sent, or neither.
func (t *tab) mediaAnswer(ctx context.Context, v *viewer, a *apppb.BrowserMediaAnswer) error {
	t.mu.Lock()
	ask := t.media.ask
	if ask == nil || ask.GetAsk() != a.GetAsk() {
		t.mu.Unlock()
		return nil
	}
	t.media.ask = nil
	t.media.timer.Stop()
	chosen := [2]apppb.BrowserMediaSource{a.GetAudio(), a.GetVideo()}
	if !ask.GetAskAudio() {
		chosen[0] = apppb.BrowserMediaSource_BROWSER_MEDIA_SOURCE_UNSPECIFIED
	}
	if !ask.GetAskVideo() {
		chosen[1] = apppb.BrowserMediaSource_BROWSER_MEDIA_SOURCE_UNSPECIFIED
	}
	var files [2]*mediaFile
	sources := [2]browser.MediaSource{}
	for i, c := range chosen {
		switch c {
		case apppb.BrowserMediaSource_BROWSER_MEDIA_SOURCE_DEVICE:
			sources[i] = browser.MediaDevice
		case apppb.BrowserMediaSource_BROWSER_MEDIA_SOURCE_FILE:
			if sent := t.media.sent[v]; sent != nil && sent[i] != nil && sent[i].done {
				files[i] = sent[i]
				sources[i] = browser.MediaFile
			}
		}
	}
	if sources[0] == browser.MediaDevice || sources[1] == browser.MediaDevice {
		if t.media.from != v {
			t.media.from, t.media.audio, t.media.video = v, false, false
		}
		t.media.audio = t.media.audio || sources[0] == browser.MediaDevice
		t.media.video = t.media.video || sources[1] == browser.MediaDevice
	}
	t.showMedia()
	t.mu.Unlock()
	if sources == [2]browser.MediaSource{} {
		return t.page.AnswerMedia(ctx, a.GetAsk(), browser.MediaNone, browser.MediaNone, "NotAllowedError")
	}
	for i, f := range files {
		if f != nil {
			if err := t.page.LoadMedia(ctx, i == 1, f.kind, f.data); err != nil {
				return t.page.AnswerMedia(ctx, a.GetAsk(), browser.MediaNone, browser.MediaNone, "NotReadableError")
			}
		}
	}
	return t.page.AnswerMedia(ctx, a.GetAsk(), sources[0], sources[1], "")
}

// mediaChunk passes on what viewer v's devices sent, if the page has them.
func (t *tab) mediaChunk(ctx context.Context, v *viewer, c *apppb.BrowserMediaChunk) error {
	t.mu.Lock()
	ok := t.media.from == v && (c.GetVideo() && t.media.video || !c.GetVideo() && t.media.audio)
	t.mu.Unlock()
	if !ok {
		return nil
	}
	if c.GetVideo() {
		return t.page.FeedVideo(ctx, c.GetData())
	}
	rate := int(c.GetSampleRate())
	if rate < 8000 || rate > 96000 || len(c.GetData())%2 != 0 {
		return invalid("malformed audio")
	}
	return t.page.FeedAudio(ctx, c.GetData(), rate)
}

// mediaFilePart takes a part of a file viewer v sends, to answer with.
func (t *tab) mediaFilePart(v *viewer, f *apppb.BrowserMediaFile) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.media.sent == nil {
		t.media.sent = map[*viewer]*[2]*mediaFile{}
	}
	sent := t.media.sent[v]
	if sent == nil {
		sent = &[2]*mediaFile{}
		t.media.sent[v] = sent
	}
	i := kindIndex(f.GetVideo())
	if sent[i] == nil || sent[i].done {
		sent[i] = &mediaFile{kind: f.GetType()}
	}
	if len(sent[i].data)+len(f.GetData()) > maxMediaFile {
		sent[i] = nil
		return invalid("the file is too large")
	}
	sent[i].data = append(sent[i].data, f.GetData()...)
	sent[i].done = f.GetLast()
	return nil
}

// mediaEnded takes the page's stopping every track it was given.
func (t *tab) mediaEnded() {
	t.mu.Lock()
	t.media.from, t.media.audio, t.media.video = nil, false, false
	t.showMedia()
	t.mu.Unlock()
}

// mediaGone forgets the page's media, as its document is replaced.
func (t *tab) mediaGone() {
	t.mu.Lock()
	if t.media.ask != nil {
		t.media.timer.Stop()
		t.media.ask = nil
	}
	t.media.from, t.media.audio, t.media.video = nil, false, false
	t.showMedia()
	t.mu.Unlock()
}

// mediaLeft forgets viewer v, gone: what it sent, and its devices, which
// the page no longer hears or sees.
func (t *tab) mediaLeft(ctx context.Context, v *viewer) {
	t.mu.Lock()
	delete(t.media.sent, v)
	had := t.media.from == v
	if had {
		t.media.from, t.media.audio, t.media.video = nil, false, false
	}
	t.mu.Unlock()
	if had {
		_ = t.page.EndMedia(ctx)
	}
}

// setMediaFiles has files, either nil for none, played to the page as
// its microphone and camera in place of a viewer's devices, from its
// next asking on.
func (t *tab) setMediaFiles(audio, video *mediaFile) {
	t.mu.Lock()
	t.media.files = [2]*mediaFile{audio, video}
	// An asking waiting for a viewer, they may answer now.
	ask := t.media.ask
	if ask != nil && (!ask.GetAskAudio() || audio != nil) && (!ask.GetAskVideo() || video != nil) {
		t.media.timer.Stop()
		t.media.ask = nil
		t.showMedia()
	} else {
		ask = nil
	}
	t.mu.Unlock()
	if ask != nil {
		t.answerWithFiles(ask.GetAsk(), ask.GetAskAudio(), ask.GetAskVideo(), audio, video)
	}
}
