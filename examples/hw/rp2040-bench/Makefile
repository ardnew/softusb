all: rp2040-bench.elf

rp2040-bench.elf: main.go
	tinygo build -target=pico -serial=none -size=short -o $@ .

flash: rp2040-bench.elf
	printf 'r\nh\nloadfile rp2040-bench.elf\nr\ng\nq\n' | \
		JLinkExe -NoGui 1 -device RP2040_M0_0 -if SWD -speed 4000 -autoconnect 1

clean:
	rm -f rp2040-bench.elf

.PHONY: all flash clean
