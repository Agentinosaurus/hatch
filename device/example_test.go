package device_test

import (
	"context"
	"time"

	"github.com/agentinosaurus/hatch/device"
)

func ExampleConnect() {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client, err := device.Connect(ctx, device.Target{
		Stream: device.Endpoint{URL: "rtsps://192.168.42.23/live"},
	}, device.Options{})
	if err != nil {
		return
	}
	caps := client.Capabilities()
	if caps.ONVIF.Analytics {
		err = client.ONVIF.Analytics.Subscribe(ctx, func(scene device.Scene) error {
			// Use the device clock and native coordinate transform for this source.
			for _, frame := range scene.ONVIF.Analytics {
				_ = frame.UTC
			}
			return nil
		})
		if err != nil {
			return
		}
	}
}

func ExampleReadState() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	state, err := device.ReadState(ctx, device.Target{
		Shelly: device.Endpoint{URL: "https://192.168.42.24"},
	}, device.Options{})
	if err != nil {
		return
	}
	for _, sensor := range state.Shelly {
		if sensor.Celsius != nil {
			_ = *sensor.Celsius
		}
	}
}
