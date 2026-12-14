package probe

import "testing"

// TestExifCameraIdentityFallbacks covers #726: videos with no EXIF block
// still get a camera make/model/serial from their container tags. The device
// rows are the real tags from the owner's clips (exiftool -j -n -G); the
// Apple and precedence rows are synthetic.
func TestExifCameraIdentityFallbacks(t *testing.T) {
	cases := []struct {
		name                            string
		row                             map[string]any
		wantMake, wantModel, wantSerial string
	}{
		{
			name: "DJI Neo 2 encoder",
			row: map[string]any{
				"QuickTime:Encoder":  "DJI NEO2",
				"QuickTime:Category": "pb_file:dvtm_NEO2.proto;model_name:FC9470;",
			},
			wantMake: "DJI", wantModel: "NEO2",
		},
		{
			name:     "DJI Osmo Pocket 3 encoder",
			row:      map[string]any{"QuickTime:Encoder": "DJI OsmoPocket3"},
			wantMake: "DJI", wantModel: "OsmoPocket3",
		},
		{
			name:     "DJI Osmo Action 4 encoder",
			row:      map[string]any{"QuickTime:Encoder": "DJI OsmoAction4"},
			wantMake: "DJI", wantModel: "OsmoAction4",
		},
		{
			name: "Google Pixel Android tags",
			row: map[string]any{
				"QuickTime:AndroidManufacturer": "Google",
				"QuickTime:AndroidModel":        "Pixel 10 Pro Fold",
				"QuickTime:AndroidVersion":      "16",
			},
			wantMake: "Google", wantModel: "Pixel 10 Pro Fold",
		},
		{
			name: "Google Pixel Android tags (ExifTool 13.68 AndroidMake)",
			row: map[string]any{
				"QuickTime:AndroidMake":    "Google",
				"QuickTime:AndroidModel":   "Pixel 10 Pro Fold",
				"QuickTime:AndroidVersion": "16",
			},
			wantMake: "Google", wantModel: "Pixel 10 Pro Fold",
		},
		{
			name: "Google Pixel AndroidMake only",
			row: map[string]any{
				"QuickTime:AndroidMake": "Google",
			},
			wantMake: "Google",
		},
		{
			name: "Samsung Android 7 carries no identity",
			row:  map[string]any{"QuickTime:AndroidVersion": "7.0"},
		},
		{
			name: "Sony XAVC XML with placeholder serial",
			row: map[string]any{
				"XML:DeviceManufacturer": "Sony",
				"XML:DeviceModelName":    "ILCE-7RM3",
				"XML:DeviceSerialNo":     float64(4294967295),
			},
			wantMake: "Sony", wantModel: "ILCE-7RM3",
		},
		{
			name: "Canon EXIF wins, serial from InternalSerialNumber",
			row: map[string]any{
				"EXIF:Make":                       "Canon",
				"EXIF:Model":                      "Canon EOS 600D",
				"MakerNotes:InternalSerialNumber": "ZA0010616",
				"QuickTime:Encoder":               "DJI NEO2",
			},
			wantMake: "Canon", wantModel: "Canon EOS 600D", wantSerial: "ZA0010616",
		},
		{
			name: "Apple QuickTime atoms",
			row: map[string]any{
				"QuickTime:Make":  "Apple",
				"QuickTime:Model": "iPhone 15 Pro",
			},
			wantMake: "Apple", wantModel: "iPhone 15 Pro",
		},
		{
			name: "Apple Keys atoms",
			row: map[string]any{
				"Keys:Make":  "Apple",
				"Keys:Model": "iPhone 15 Pro",
			},
			wantMake: "Apple", wantModel: "iPhone 15 Pro",
		},
		{
			name: "XML outranks Android and the DJI encoder",
			row: map[string]any{
				"XML:DeviceManufacturer":        "Sony",
				"XML:DeviceModelName":           "ILCE-7RM3",
				"QuickTime:AndroidManufacturer": "Google",
				"QuickTime:AndroidModel":        "Pixel",
				"QuickTime:Encoder":             "DJI NEO2",
				"XML:DeviceSerialNo":            "1234567",
			},
			wantMake: "Sony", wantModel: "ILCE-7RM3", wantSerial: "1234567",
		},
		{
			name: "make-only DJI pair takes its model from the encoder",
			row: map[string]any{
				"QuickTime:Make":    "DJI",
				"QuickTime:Encoder": "DJI OsmoAction4",
			},
			wantMake: "DJI", wantModel: "OsmoAction4",
		},
		{
			name: "make-only non-DJI pair never borrows the DJI encoder model",
			row: map[string]any{
				"EXIF:Make":         "Canon",
				"QuickTime:Encoder": "DJI NEO2",
			},
			wantMake: "Canon",
		},
		{
			name: "GoPro HERO13 Black: make from the GoPro tracks, GPMF serial not read",
			row: map[string]any{
				"QuickTime:Model":              "HERO13 Black",
				"QuickTime:CameraSerialNumber": "C3531325432988",
				"QuickTime:FirmwareVersion":    "H24.01.02.10.00",
				"QuickTime:CompressorName":     "GoPro H.265 encoder",
				"QuickTime:HandlerDescription": "GoPro MET",
			},
			wantMake: "GoPro", wantModel: "HERO13 Black",
		},
		{
			name: "GoPro AVC clip identified by its compressor alone",
			row: map[string]any{
				"QuickTime:Model":          "HERO9 Black",
				"QuickTime:CompressorName": "GoPro AVC encoder",
			},
			wantMake: "GoPro", wantModel: "HERO9 Black",
		},
		{
			name: "GoPro clip identified by its metadata track alone",
			row: map[string]any{
				"QuickTime:Model":              "HERO12 Black",
				"QuickTime:HandlerDescription": "GoPro MET",
			},
			wantMake: "GoPro", wantModel: "HERO12 Black",
		},
		{
			name: "remuxed HERO clip keeps its make from the model name",
			row: map[string]any{
				"QuickTime:Model":              "HERO11 Black",
				"QuickTime:CompressorName":     "Lavf60.16.100",
				"QuickTime:HandlerDescription": "VideoHandler",
			},
			wantMake: "GoPro", wantModel: "HERO11 Black",
		},
		{
			name:     "remuxed GoPro Max clip keeps its make from the model name",
			row:      map[string]any{"QuickTime:Model": "GoPro Max"},
			wantMake: "GoPro", wantModel: "GoPro Max",
		},
		{
			name:      "a model merely starting with HERO is not a GoPro",
			row:       map[string]any{"QuickTime:Model": "HEROIC X"},
			wantModel: "HEROIC X",
		},
		{
			name: "a name merely starting with GoPro is not a GoPro track",
			row: map[string]any{
				"QuickTime:Model":          "X1",
				"QuickTime:CompressorName": "GoProX encoder",
			},
			wantModel: "X1",
		},
		{
			name: "model-only pair from another vendor gets no GoPro make",
			row: map[string]any{
				"QuickTime:Model":          "Pixel 8",
				"QuickTime:CompressorName": "AVC Coding",
			},
			wantModel: "Pixel 8",
		},
		{
			name: "a stated make is never replaced by GoPro",
			row: map[string]any{
				"QuickTime:Make":           "Acme",
				"QuickTime:Model":          "Cam 1",
				"QuickTime:CompressorName": "GoPro AVC encoder",
			},
			wantMake: "Acme", wantModel: "Cam 1",
		},
		{
			name:     "non-DJI encoder is ignored",
			row:      map[string]any{"QuickTime:Encoder": "Lavf60.16.100"},
			wantMake: "", wantModel: "",
		},
		{
			name: "EXIF serial wins over maker notes",
			row: map[string]any{
				"EXIF:SerialNumber":               "111",
				"MakerNotes:SerialNumber":         "222",
				"MakerNotes:InternalSerialNumber": "333",
			},
			wantSerial: "111",
		},
		{
			name: "all-zero serials are skipped",
			row: map[string]any{
				"EXIF:SerialNumber":       "0000000000",
				"MakerNotes:SerialNumber": "222",
			},
			wantSerial: "222",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := exifResultFromRow(tc.row)
			if got.Make != tc.wantMake || got.Model != tc.wantModel {
				t.Errorf("make/model = %q/%q, want %q/%q", got.Make, got.Model, tc.wantMake, tc.wantModel)
			}
			if got.SerialNumber != tc.wantSerial {
				t.Errorf("serial = %q, want %q", got.SerialNumber, tc.wantSerial)
			}
		})
	}
}
