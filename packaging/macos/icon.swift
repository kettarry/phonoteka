import AppKit
import Foundation

// Each representation is rendered at its destination size so the silhouettes
// and contrasting spine bands remain clear in the Finder list and the Dock.
func color(_ rgb: Int, alpha: CGFloat = 1) -> NSColor {
  NSColor(
    srgbRed: CGFloat(rgb >> 16) / 255, green: CGFloat((rgb >> 8) & 255) / 255,
    blue: CGFloat(rgb & 255) / 255, alpha: alpha)
}

func rounded(_ rect: CGRect, _ radius: CGFloat, _ top: NSColor, _ bottom: NSColor) {
  NSGradient(starting: top, ending: bottom)!.draw(
    in: NSBezierPath(roundedRect: rect, xRadius: radius, yRadius: radius), angle: -90)
}

func spine(
  x: CGFloat, y: CGFloat, width: CGFloat, height: CGFloat, tilt: CGFloat, orange: Bool,
  detailed: Bool
) {
  NSGraphicsContext.saveGraphicsState()
  let transform = NSAffineTransform()
  transform.translateX(by: x, yBy: y)
  transform.rotate(byDegrees: tilt)
  transform.concat()
  let rect = CGRect(x: 0, y: 0, width: width, height: height)
  let outline = NSBezierPath(roundedRect: rect, xRadius: 3, yRadius: 3)
  NSGraphicsContext.saveGraphicsState()
  let shadow = NSShadow()
  shadow.shadowOffset = CGSize(width: 0.6, height: -1.2)
  shadow.shadowBlurRadius = 1.4
  shadow.shadowColor = color(0x00190e, alpha: 0.56)
  shadow.set()
  (orange ? color(0xad512d) : color(0xdac6a0)).setFill()
  outline.fill()
  NSGraphicsContext.restoreGraphicsState()
  outline.addClip()
  let stops =
    orange
    ? [color(0xb95632), color(0xe98955), color(0xd56f40), color(0xaf5031)]
    : [color(0xceba95), color(0xffefd2), color(0xf0deb9), color(0xd6c29d)]
  NSGradient(colors: stops)!.draw(in: rect, angle: 0)
  color(0x274938).setFill()
  CGRect(x: 0, y: height * 0.71, width: width, height: 3.8).fill()
  if detailed {
    for y in [2.4, height - 3] {
      color(0x443620, alpha: 0.20).setFill()
      CGRect(x: 0, y: y, width: width, height: 0.7).fill()
    }
    color(0xffffff, alpha: 0.32).setFill()
    CGRect(x: 1.3, y: 0, width: 0.65, height: height).fill()
  }
  NSGraphicsContext.restoreGraphicsState()
}

func icon(pixels: Int) throws -> Data {
  guard
    let bitmap = NSBitmapImageRep(
      bitmapDataPlanes: nil, pixelsWide: pixels, pixelsHigh: pixels, bitsPerSample: 8,
      samplesPerPixel: 4, hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB,
      bytesPerRow: 0, bitsPerPixel: 0),
    let context = NSGraphicsContext(bitmapImageRep: bitmap)
  else { throw CocoaError(.coderInvalidValue) }
  NSGraphicsContext.saveGraphicsState()
  NSGraphicsContext.current = context
  defer { NSGraphicsContext.restoreGraphicsState() }
  let scale = CGFloat(pixels) / 128
  context.cgContext.scaleBy(x: scale, y: scale)
  rounded(CGRect(x: 8, y: 8, width: 112, height: 112), 25, color(0x194c38), color(0x073222))
  let detailed = pixels >= 64
  spine(x: 27, y: 26, width: 22, height: 76, tilt: 0, orange: false, detailed: detailed)
  spine(x: 51, y: 26, width: 19, height: 59, tilt: 0, orange: false, detailed: detailed)
  spine(x: 80, y: 26, width: 19, height: 67, tilt: 8, orange: true, detailed: detailed)
  guard let data = bitmap.representation(using: .png, properties: [:]) else {
    throw CocoaError(.fileWriteUnknown)
  }
  return data
}

let directory = URL(fileURLWithPath: CommandLine.arguments[1], isDirectory: true)
try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
for points in [16, 32, 128, 256, 512] {
  for scale in [1, 2] {
    let suffix = scale == 1 ? "" : "@2x"
    try icon(pixels: points * scale).write(
      to: directory.appendingPathComponent("icon_\(points)x\(points)\(suffix).png"))
  }
}
