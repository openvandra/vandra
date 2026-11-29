import Foundation
import Testing

@testable import Vandra

@Test func downloadNeverReplacesAFile() {
    let folder = URL(fileURLWithPath: "/downloads")
    let taken: Set = ["clip.mp4", "clip 2.mp4", "notes"]
    #expect(uniqueFile(in: folder, named: "clip.mp4", taken: taken.contains).lastPathComponent == "clip 3.mp4")
    #expect(uniqueFile(in: folder, named: "notes", taken: taken.contains).lastPathComponent == "notes 2")
    #expect(uniqueFile(in: folder, named: "new.png", taken: taken.contains).lastPathComponent == "new.png")
}

@Test func downloadNameNamesNoFolder() {
    #expect(safeFileName("../../etc/passwd") == "..-..-etc-passwd")
    #expect(safeFileName("..") == "Download")
    #expect(safeFileName(" \n") == "Download")
}
