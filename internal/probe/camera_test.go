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
