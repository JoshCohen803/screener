package main

import "testing"

func TestParseDevList(t *testing.T) {
	body := "<xml>\n\t<devices>\n\t\t<device id=\"0\" name=\"Microsoft Sound Mapper - Input\" hostapi=\"MME\" inputs=\"2\" outputs=\"0\" />\n" +
		"\t\t<device id=\"1\" name=\"Livewire In 02 (Axia IP-Audio Dri\" hostapi=\"MME\" inputs=\"2\" outputs=\"0\" />\n" +
		"\t\t<device id=\"2\" name=\"Speakers & Mic (Realtek\xae Audio)\" hostapi=\"Windows DirectSound\" inputs=\"0\" outputs=\"2\" />\n" +
		"\t</devices>\n\t<bindings>\n\t\t<ring device=\"-1\" />\n\t</bindings>\n</xml>\n"
	d, err := parseDevList(body)
	if err != "" || len(d) != 3 || d[1].Name != "Livewire In 02 (Axia IP-Audio Dri" || d[2].Name != "Speakers & Mic (Realtek® Audio)" || d[2].Outputs != 2 {
		t.Fatalf("got %+v %q", d, err)
	}
}
