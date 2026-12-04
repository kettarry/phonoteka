import Foundation

let files = FileManager.default
let source = URL(fileURLWithPath: CommandLine.arguments[1])
let destination = URL(fileURLWithPath: CommandLine.arguments[2])
if files.fileExists(atPath: destination.path) {
  _ = try files.replaceItemAt(destination, withItemAt: source, options: .usingNewMetadataOnly)
} else {
  try files.moveItem(at: source, to: destination)
}
