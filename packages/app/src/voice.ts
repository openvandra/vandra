import { create, fromBinary, type MessageInitShape, toBinary } from "@bufbuild/protobuf";
import type { CommandOutcome, Remote } from "@openvandra/keywire/state";
import { API, declared } from "./api.ts";
import {
  type Dictation,
  DictationSchema,
  RemoveVoiceSchema,
  SaveVoiceSchema,
  StartDictationSchema,
  type Voice,
  type VoiceReach,
  VoiceReachSchema,
  VoiceSchema,
} from "./gen/vandra/app/v1/voice_pb.ts";

export {
  type Dictation,
  type SaveVoice,
  type Voice,
  VoiceEngineKind,
  type VoiceReach,
  VoiceReachSchema,
  VoiceSchema,
  type VolcVoice,
  type WsVoice,
} from "./gen/vandra/app/v1/voice_pb.ts";

// VOICE is the collection of the Network's voice setting: one entity, id
// VOICE, while an engine is set.
export const VOICE = "voice";

// VoiceSetting is what saveVoice sets.
export type VoiceSetting = MessageInitShape<typeof SaveVoiceSchema>;

export const decodeVoice = (data: Uint8Array): Voice => fromBinary(VoiceSchema, data);

// VOICE_ROUTES is the collection of how a Node reaches the engine: one
// entity, id VOICE_ROUTES, while an engine is set.
export const VOICE_ROUTES = "voice-routes";

export const decodeVoiceReach = (data: Uint8Array): VoiceReach =>
  fromBinary(VoiceReachSchema, data);

// saveVoice sets the Network's speech recognition engine; a secret left
// empty keeps the one held for the same kind of engine.
export function saveVoice(
  client: Pick<Remote, "command">,
  voice: VoiceSetting,
): Promise<CommandOutcome> {
  return client.command(
    declared(API.voiceSave).name,
    toBinary(SaveVoiceSchema, create(SaveVoiceSchema, voice)),
  );
}

// removeVoice turns dictation off for the Network.
export function removeVoice(client: Pick<Remote, "command">): Promise<CommandOutcome> {
  return client.command(
    declared(API.voiceRemove).name,
    toBinary(RemoveVoiceSchema, create(RemoveVoiceSchema)),
  );
}

// DictationChannel is one take: its audio goes, the words come.
export interface DictationChannel {
  // send sends PCM, s16le, 16 kHz, mono: an even number of bytes.
  send(pcm: Uint8Array): Promise<void>;
  // next resolves with the words made out so far as they change, or null
  // once the Node has sent the last; it rejects with the Node's Failure.
  next(): Promise<Dictation | null>;
  // end says the take is done, with an empty message: the last words
  // follow, then the Node ends the channel.
  end(): Promise<void>;
  // abandon drops the take at once.
  abandon(): void;
}

// openDictation starts a take; language, a BCP 47 tag or empty, is what
// the speaker likely speaks.
export async function openDictation(
  client: Pick<Remote, "openChannel">,
  language = "",
): Promise<DictationChannel> {
  const ch = await client.openChannel(
    declared(API.voiceDictate).name,
    toBinary(StartDictationSchema, create(StartDictationSchema, { language })),
  );
  return {
    send: (pcm) => ch.send(pcm),
    async next() {
      const data = await ch.recv();
      if (data !== null) return fromBinary(DictationSchema, data);
      // The Node has ended it, after the last words: this side ends too.
      await ch.close().catch(() => {});
      return null;
    },
    end: () => ch.send(new Uint8Array()),
    abandon: () => ch.abandon(),
  };
}
