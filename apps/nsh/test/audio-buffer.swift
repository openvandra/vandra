import Foundation

@main
struct AudioBufferCheck {
    static func main() {
        var frames = PcmFrames()
        assert(!frames.append(Data()))
        assert(!frames.append(Data([1])))
        assert(!frames.append(Data(repeating: 0, count: 8194)))
        for i in 0..<32 { assert(frames.append(Data([UInt8(i), 0]))) }
        assert(!frames.append(Data([0, 0])))
        for i in 0..<32 { assert(frames.take() == Data([UInt8(i), 0])) }
        assert(frames.take() == nil)
        assert(frames.append(Data([1, 0])))
        frames.removeAll()
        assert(frames.take() == nil)
        print("Synthetic PCM bounds and ordered drain passed")
    }
}
