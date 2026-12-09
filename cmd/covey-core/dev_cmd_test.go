// Tests how `covey dev` turns command lines into developer requests.
package main

import (
	"reflect"
	"strings"
	"testing"

	"covey/internal/devmode"
)

func TestParseDevRequest(t *testing.T) {
	cases := []struct {
		args []string
		want devmode.Request
		out  string
	}{
		{[]string{"tap", "#12"}, devmode.Request{"op": "tap", "id": 12}, ""},
		{[]string{"tap", "120.5, 40"}, devmode.Request{"op": "tap", "x": 120.5, "y": 40.0}, ""},
		{[]string{"tap", "Add Device", "--long"}, devmode.Request{"op": "tap", "text": "Add Device", "long": true}, ""},
		{[]string{"text", "Name", "hello world"}, devmode.Request{"op": "text", "text": "Name", "value": "hello world"}, ""},
		{[]string{"scroll", "down"}, devmode.Request{"op": "scroll", "direction": "down"}, ""},
		{[]string{"scroll", "#3", "up"}, devmode.Request{"op": "scroll", "id": 3, "direction": "up"}, ""},
		{[]string{"drag", "1,2", "3,4"}, devmode.Request{"op": "drag", "from": []float64{1, 2}, "to": []float64{3, 4}}, ""},
		{[]string{"logs", "-n", "50", "--grep", "flutter"}, devmode.Request{"op": "logs", "lines": 50, "grep": "flutter"}, ""},
		{[]string{"tree", "--all"}, devmode.Request{"op": "tree", "all": true}, ""},
		{[]string{"screenshot", "-o", "a.png", "--scale", "2"}, devmode.Request{"op": "screenshot", "scale": 2.0}, "a.png"},
	}
	for _, c := range cases {
		got, out, err := parseDevRequest(c.args, nil)
		if err != nil || !reflect.DeepEqual(got, c.want) || out != c.out {
			t.Errorf("%v: got %v %q %v", c.args, got, out, err)
		}
	}
	for _, bad := range [][]string{{}, {"tap"}, {"drag", "1,2", "x"}, {"screenshot", "--scale", "9"}, {"wat"}, {"back", "now"}} {
		if _, _, err := parseDevRequest(bad, nil); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	raw, _, err := parseDevRequest([]string{"raw", "-"}, strings.NewReader(`{"op":"tap","text":"Open"}`))
	if err != nil || raw.Op() != "tap" || raw["text"] != "Open" {
		t.Fatal(raw, err)
	}
}
