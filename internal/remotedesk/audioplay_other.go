//go:build !linux || android

package remotedesk

import "errors"

// AudioPlayer is only available on Linux desktops; other viewers relay
// packets to their app.
type AudioPlayer struct{}

func NewAudioPlayer() (*AudioPlayer, error) {
	return nil, errors.New("audio playback is not available here")
}

func (p *AudioPlayer) Push(AudioPacket) {}
func (p *AudioPlayer) Close()           {}
