import AppKit

extension NSView {
    /// Capture directly in sRGB. The default caching bitmap uses the display's
    /// ICC profile, whose eight-bit channel values can differ from the palette.
    @MainActor func sRGBSnapshot() throws -> NSBitmapImageRep {
        let scale = window?.backingScaleFactor ?? 1
        guard let storage = NSBitmapImageRep(bitmapDataPlanes: nil,
            pixelsWide: Int((bounds.width * scale).rounded(.up)), pixelsHigh: Int((bounds.height * scale).rounded(.up)),
            bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false,
            colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0),
              let bitmap = storage.retagging(with: .sRGB) else { throw CocoaError(.coderInvalidValue) }
        bitmap.size = bounds.size
        cacheDisplay(in: bounds, to: bitmap)
        return bitmap
    }
}

extension NSBitmapImageRep {
    func isDraculaBackground(x: Int, y: Int) -> Bool {
        var rgba = [Int](repeating: 0, count: 4)
        getPixel(&rgba, atX: x, y: y)
        return rgba == [40, 42, 54, 255]
    }
}
