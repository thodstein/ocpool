package tray

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
)

// GenerateICO рисует круглую иконку заданного цвета и возвращает валидный
// .ico (32bpp BMP DIB, 32x32) — совместим с Windows Shell и go-winres.
func GenerateICO(c color.RGBA, size int) []byte {
	if size <= 0 {
		size = 32
	}
	// Пиксели XOR (BGRA, снизу вверх).
	xor := make([]byte, 0, size*size*4)
	for y := size - 1; y >= 0; y-- {
		for x := 0; x < size; x++ {
			cx := float64(x) + 0.5 - float64(size)/2
			cy := float64(y) + 0.5 - float64(size)/2
			dist := math.Sqrt(cx*cx+cy*cy) / (float64(size) / 2)
			// Мягкий край + светлая обводка.
			r, g, b := c.R, c.G, c.B
			if dist > 0.78 && dist <= 0.9 {
				r, g, b = 245, 245, 250
			}
			alpha := uint8(0)
			if dist <= 0.9 {
				alpha = 255
				if dist > 0.86 {
					alpha = uint8(255 * (0.9 - dist) / 0.04)
				}
			}
			xor = append(xor, b, g, r, alpha)
		}
	}
	// AND-маска: (size+31)/32 * 4 байт на строку, все нули (альфа-канал решает).
	rowBytes := ((size + 31) / 32) * 4
	andMask := make([]byte, rowBytes*size)

	var buf bytes.Buffer
	// ICONDIR
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0)) // reserved
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // type=icon
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // count
	// ICONDIRENTRY
	imageSize := uint32(40 + len(xor) + len(andMask))
	buf.WriteByte(byte(size))                                 // width
	buf.WriteByte(byte(size))                                 // height
	buf.WriteByte(0)                                          // colorCount
	buf.WriteByte(0)                                          // reserved
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))    // planes
	_ = binary.Write(&buf, binary.LittleEndian, uint16(32))   // bitCount
	_ = binary.Write(&buf, binary.LittleEndian, imageSize)    // bytesInRes
	_ = binary.Write(&buf, binary.LittleEndian, uint32(6+16)) // imageOffset
	// BITMAPINFOHEADER
	_ = binary.Write(&buf, binary.LittleEndian, uint32(40))    // biSize
	_ = binary.Write(&buf, binary.LittleEndian, int32(size))   // biWidth
	_ = binary.Write(&buf, binary.LittleEndian, int32(size*2)) // biHeight (XOR+AND)
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))     // biPlanes
	_ = binary.Write(&buf, binary.LittleEndian, uint16(32))    // biBitCount
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))     // biCompression
	_ = binary.Write(&buf, binary.LittleEndian, imageSize-40)  // biSizeImage
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))      // biXPelsPerMeter
	_ = binary.Write(&buf, binary.LittleEndian, int32(0))      // biYPelsPerMeter
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))     // biClrUsed
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))     // biClrImportant
	buf.Write(xor)
	buf.Write(andMask)
	return buf.Bytes()
}

// GeneratePNG — вспомогательная PNG-версия (для документации/отладки).
func GeneratePNG(c color.RGBA, size int) []byte {
	if size <= 0 {
		size = 64
	}
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			cx := float64(x) + 0.5 - float64(size)/2
			cy := float64(y) + 0.5 - float64(size)/2
			dist := math.Sqrt(cx*cx+cy*cy) / (float64(size) / 2)
			if dist <= 0.88 {
				img.SetRGBA(x, y, c)
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}
