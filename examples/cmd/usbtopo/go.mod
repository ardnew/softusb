module github.com/ardnew/softusb/examples/cmd/usbtopo

go 1.27.3

require (
	github.com/ardnew/softusb v0.0.0
	github.com/ardnew/softusb/adapters/darwin v0.0.0
	github.com/ardnew/softusb/adapters/linux v0.0.0
	github.com/ardnew/softusb/adapters/windows v0.0.0
)

replace (
	github.com/ardnew/softusb => ../../..
	github.com/ardnew/softusb/adapters/darwin => ../../../adapters/darwin
	github.com/ardnew/softusb/adapters/linux => ../../../adapters/linux
	github.com/ardnew/softusb/adapters/windows => ../../../adapters/windows
)
