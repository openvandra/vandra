import {
  type DescFile,
  type DescMethod,
  fromBinary,
  getExtension,
  isFieldSet,
} from "@bufbuild/protobuf";
import { BinaryReader, WireType } from "@bufbuild/protobuf/wire";
import {
  type DescriptorProto,
  type EnumDescriptorProto,
  type FieldDescriptorProto,
  FieldDescriptorProto_Type,
  FieldDescriptorProtoSchema,
  type FileDescriptorProto,
  FileDescriptorSetSchema,
} from "@bufbuild/protobuf/wkt";
import { API, declared, declaredMethod, declaredSurfaces, type Surface } from "@vandra/app";

// How the interface a Node serves compares with the one nsh is built on.
// Both are the declarations in api.proto: the Node answers its own.

type Served = { kind: number; input: string; output: string; frames: string };
type Interface = {
  methods: Map<string, Served>;
  surfaces: Map<string, Surface>;
  messages: Map<string, DescriptorProto>;
  enums: Map<string, EnumDescriptorProto>;
};

export type CompareOptions = {
  // Whole-object overwrite: refuse extra fields or enum values on the Node,
  // because saving back would silently clear newer settings.
  overwrite?: boolean;
  // Actual protobuf payload for this call: missing fields or enum values on
  // the Node are refused only when this payload actually carries them.
  payload?: Uint8Array;
  // Exact proto field paths (".pkg.Msg.field") known not to be read by nsh
  // for this operation's dependencies.
  unusedReads?: ReadonlySet<string>;
  // Exact proto field paths that degrade to proto3 zero values on older Nodes.
  optionalReads?: ReadonlySet<string>;
  // Enum values (".pkg.Enum" -> names) that older Nodes never send.
  optionalReadEnums?: ReadonlyMap<string, ReadonlySet<string>>;
};

function read(files: Iterable<FileDescriptorProto>): Interface {
  const out: Interface = {
    methods: new Map(),
    surfaces: new Map(),
    messages: new Map(),
    enums: new Map(),
  };
  const nest = (scope: string, messages: DescriptorProto[], enums: EnumDescriptorProto[]) => {
    for (const e of enums) out.enums.set(`${scope}.${e.name}`, e);
    for (const m of messages) {
      out.messages.set(`${scope}.${m.name}`, m);
      nest(`${scope}.${m.name}`, m.nestedType, m.enumType);
    }
  };
  for (const file of files) {
    nest(file.package ? `.${file.package}` : "", file.messageType, file.enumType);
    for (const service of file.service) {
      if (service.options)
        for (const s of getExtension(service.options, declaredSurfaces))
          out.surfaces.set(s.name, s);
      for (const m of service.method) {
        if (!m.options) continue;
        const { name, kind, frames } = getExtension(m.options, declaredMethod);
        out.methods.set(name, { kind, input: m.inputType, output: m.outputType, frames });
      }
    }
  }
  return out;
}

function ownFiles(): FileDescriptorProto[] {
  const files = new Map<string, FileDescriptorProto>();
  const add = (file: DescFile) => {
    if (files.has(file.name)) return;
    files.set(file.name, file.proto);
    file.dependencies.forEach(add);
  };
  add(API.apiCatalogue.parent.file);
  return [...files.values()];
}

let kept: Interface | undefined;
const own = () => {
  kept ??= read(ownFiles());
  return kept;
};

function oneofName(msg: DescriptorProto, field: FieldDescriptorProto): string | undefined {
  if (field.proto3Optional || !isFieldSet(field, FieldDescriptorProtoSchema.field.oneofIndex))
    return undefined;
  return msg.oneofDecl[field.oneofIndex]?.name;
}

function sameFieldMeta(
  mine: DescriptorProto,
  fa: FieldDescriptorProto,
  its: DescriptorProto,
  fb: FieldDescriptorProto,
): boolean {
  return (
    fb.name === fa.name &&
    fb.type === fa.type &&
    fb.label === fa.label &&
    fb.typeName === fa.typeName &&
    Boolean(fb.proto3Optional) === Boolean(fa.proto3Optional) &&
    oneofName(mine, fa) === oneofName(its, fb)
  );
}

const unusedKeyOf = (
  unused?: ReadonlySet<string>,
  optional?: ReadonlySet<string>,
  optionalEnums?: ReadonlyMap<string, ReadonlySet<string>>,
) => {
  const fields = [...(unused ?? []), ...(optional ?? [])].sort().join(",");
  const enums = optionalEnums
    ? [...optionalEnums]
        .sort(([a], [b]) => a.localeCompare(b))
        .map(([k, v]) => `${k}=${[...v].sort().join("|")}`)
        .join(";")
    : "";
  return enums ? `${fields}#${enums}` : fields;
};

export class ServedInterface {
  readonly #mine: Interface;
  readonly #theirs: Interface;
  readonly #same = new Map<string, boolean>();

  // catalogue is the Node's answer to "api.catalogue". ownCatalogue defaults
  // to nsh's compiled descriptors and is overridden only in tests.
  constructor(catalogue: Uint8Array, ownCatalogue?: Uint8Array) {
    this.#mine = ownCatalogue
      ? read(fromBinary(FileDescriptorSetSchema, ownCatalogue).file)
      : own();
    this.#theirs = read(fromBinary(FileDescriptorSetSchema, catalogue).file);
  }

  // takes says whether the Node takes what nsh sends as the method named
  // name, and answers what nsh reads. When payload is given, fields or enum
  // values the Node lacks are rejected only if payload actually carries them.
  takes(name: string, opts: CompareOptions = {}): boolean {
    const mine = this.#mine.methods.get(name);
    const its = this.#theirs.methods.get(name);
    if (
      !mine ||
      !its ||
      mine.kind !== its.kind ||
      mine.input !== its.input ||
      mine.output !== its.output ||
      mine.frames !== its.frames
    )
      return false;
    const overwrite = Boolean(opts.overwrite);
    const unused = opts.unusedReads;
    const optional = opts.optionalReads;
    const optionalEnums = opts.optionalReadEnums;
    const ukey = unusedKeyOf(unused, optional, optionalEnums);
    if (!this.#inputSchema(mine.input, overwrite, new Set(), { hit: false })) return false;
    if (opts.payload !== undefined && !this.#checkPayload(mine.input, opts.payload)) return false;
    if (
      !this.#readMessage(mine.output, overwrite, unused, optional, optionalEnums, ukey, new Set(), {
        hit: false,
      })
    )
      return false;
    if (mine.frames) {
      const frame = `.${mine.frames}`;
      if (
        !this.#inputSchema(frame, overwrite, new Set(), { hit: false }) ||
        !this.#readMessage(frame, overwrite, unused, optional, optionalEnums, ukey, new Set(), {
          hit: false,
        })
      )
        return false;
    }
    return true;
  }

  // shows says whether nsh reads the Node's collection name as it is meant.
  shows(
    name: string,
    opts: Pick<
      CompareOptions,
      "overwrite" | "unusedReads" | "optionalReads" | "optionalReadEnums"
    > = {},
  ): boolean {
    const mine = this.#mine.surfaces.get(name);
    const its = this.#theirs.surfaces.get(name);
    if (
      !mine ||
      !its ||
      mine.kind !== its.kind ||
      mine.row !== its.row ||
      mine.prefix !== its.prefix
    )
      return false;
    const overwrite = Boolean(opts.overwrite);
    const unused = opts.unusedReads;
    const optional = opts.optionalReads;
    const optionalEnums = opts.optionalReadEnums;
    return this.#readMessage(
      `.${mine.row}`,
      overwrite,
      unused,
      optional,
      optionalEnums,
      unusedKeyOf(unused, optional, optionalEnums),
      new Set(),
      {
        hit: false,
      },
    );
  }

  // #inputSchema checks structural compatibility of a sent message type:
  // shared fields must match in metadata, and whole-object overwrites refuse
  // extra fields or enum values on the Node. Fields missing on the Node are
  // judged per request by #checkPayload.
  #inputSchema(
    type: string,
    overwrite: boolean,
    visiting: Set<string>,
    cycle: { hit: boolean },
  ): boolean {
    if (visiting.has(type)) {
      cycle.hit = true;
      return true;
    }
    const key = `i:${type}:${overwrite ? 1 : 0}`;
    const known = this.#same.get(key);
    if (known !== undefined) return known;
    const mine = this.#mine.messages.get(type);
    const its = this.#theirs.messages.get(type);
    if (!mine || !its) {
      this.#same.set(key, false);
      return false;
    }
    visiting.add(type);
    const local = { hit: false };
    let same = true;
    for (const fa of mine.field) {
      const fb = its.field.find((f) => f.number === fa.number);
      if (!fb) continue;
      if (!sameFieldMeta(mine, fa, its, fb)) {
        same = false;
        break;
      }
      if (fa.type === FieldDescriptorProto_Type.MESSAGE) {
        if (!this.#inputSchema(fa.typeName, overwrite, visiting, local)) {
          same = false;
          break;
        }
      } else if (fa.type === FieldDescriptorProto_Type.ENUM) {
        if (!this.#inputEnum(fa.typeName, overwrite)) {
          same = false;
          break;
        }
      }
    }
    if (same && overwrite) {
      for (const fb of its.field) {
        if (!mine.field.some((fa) => fa.number === fb.number)) {
          same = false;
          break;
        }
      }
    }
    visiting.delete(type);
    if (local.hit) cycle.hit = true;
    else this.#same.set(key, same);
    return same;
  }

  #inputEnum(type: string, overwrite: boolean): boolean {
    const mine = this.#mine.enums.get(type);
    const its = this.#theirs.enums.get(type);
    if (!mine || !its) return false;
    for (const va of mine.value) {
      const vb = its.value.find((v) => v.number === va.number);
      if (vb && vb.name !== va.name) return false;
    }
    if (overwrite) {
      for (const vb of its.value) {
        if (!mine.value.some((va) => va.number === vb.number)) return false;
      }
    }
    return true;
  }

  // #checkPayload walks the encoded protobuf bytes of an actual request and
  // refuses if any populated field (at any depth) or enum value is missing
  // from the Node's declarations, or if the payload cannot be decoded.
  #checkPayload(type: string, data: Uint8Array): boolean {
    if (data.byteLength === 0) return true;
    const mine = this.#mine.messages.get(type);
    const its = this.#theirs.messages.get(type);
    if (!mine || !its) return false;
    try {
      const reader = new BinaryReader(data);
      while (reader.pos < reader.len) {
        const [fieldNo, wireType] = reader.tag();
        const fa = mine.field.find((f) => f.number === fieldNo);
        const fb = its.field.find((f) => f.number === fieldNo);
        if (!fa || !fb) return false;
        if (fa.type === FieldDescriptorProto_Type.MESSAGE) {
          if (wireType !== WireType.LengthDelimited) return false;
          if (!this.#checkPayload(fa.typeName, reader.bytes())) return false;
        } else if (fa.type === FieldDescriptorProto_Type.ENUM) {
          if (wireType === WireType.Varint) {
            if (!this.#enumHasValue(fa.typeName, reader.int32())) return false;
          } else if (wireType === WireType.LengthDelimited) {
            const packed = new BinaryReader(reader.bytes());
            while (packed.pos < packed.len) {
              if (!this.#enumHasValue(fa.typeName, packed.int32())) return false;
            }
          } else {
            return false;
          }
        } else {
          reader.skip(wireType);
        }
      }
      return true;
    } catch {
      return false;
    }
  }

  #enumHasValue(type: string, number: number): boolean {
    const mine = this.#mine.enums.get(type);
    const its = this.#theirs.enums.get(type);
    if (!mine || !its) return false;
    const va = mine.value.find((v) => v.number === number);
    const vb = its.value.find((v) => v.number === number);
    return !!va && !!vb && va.name === vb.name;
  }

  // #readMessage checks a message nsh reads from the Node (a surface row or
  // response). Any field missing on the Node is refused unless explicitly
  // listed in unused; whole-object overwrites also refuse extra fields/enums
  // on the Node. Recursive messages are checked without pre-caching true.
  #readMessage(
    type: string,
    overwrite: boolean,
    unused: ReadonlySet<string> | undefined,
    optional: ReadonlySet<string> | undefined,
    optionalEnums: ReadonlyMap<string, ReadonlySet<string>> | undefined,
    unusedKey: string,
    visiting: Set<string>,
    cycle: { hit: boolean },
  ): boolean {
    if (visiting.has(type)) {
      cycle.hit = true;
      return true;
    }
    const key = `r:${type}:${overwrite ? 1 : 0}:${unusedKey}`;
    const known = this.#same.get(key);
    if (known !== undefined) return known;
    const mine = this.#mine.messages.get(type);
    const its = this.#theirs.messages.get(type);
    if (!mine || !its) {
      this.#same.set(key, false);
      return false;
    }
    visiting.add(type);
    const local = { hit: false };
    let same = true;
    for (const fa of mine.field) {
      const fb = its.field.find((f) => f.number === fa.number);
      if (!fb) {
        const path = `${type}.${fa.name}`;
        if (!unused?.has(path) && !optional?.has(path)) {
          same = false;
          break;
        }
        continue;
      }
      if (!sameFieldMeta(mine, fa, its, fb)) {
        same = false;
        break;
      }
      if (fa.type === FieldDescriptorProto_Type.MESSAGE) {
        if (
          !this.#readMessage(
            fa.typeName,
            overwrite,
            unused,
            optional,
            optionalEnums,
            unusedKey,
            visiting,
            local,
          )
        ) {
          same = false;
          break;
        }
      } else if (fa.type === FieldDescriptorProto_Type.ENUM) {
        if (!this.#readEnum(fa.typeName, overwrite, optionalEnums)) {
          same = false;
          break;
        }
      }
    }
    if (same && overwrite) {
      for (const fb of its.field) {
        if (!mine.field.some((fa) => fa.number === fb.number)) {
          same = false;
          break;
        }
      }
    }
    visiting.delete(type);
    if (local.hit) cycle.hit = true;
    else this.#same.set(key, same);
    return same;
  }

  #readEnum(
    type: string,
    overwrite: boolean,
    optionalEnums?: ReadonlyMap<string, ReadonlySet<string>>,
  ): boolean {
    const mine = this.#mine.enums.get(type);
    const its = this.#theirs.enums.get(type);
    if (!mine || !its) return false;
    const optional = optionalEnums?.get(type);
    for (const va of mine.value) {
      const vb = its.value.find((v) => v.number === va.number);
      if (!vb) {
        if (!optional?.has(va.name)) return false;
        continue;
      }
      if (vb.name !== va.name) return false;
    }
    if (overwrite) {
      for (const vb of its.value) {
        if (!mine.value.some((va) => va.number === vb.number)) return false;
      }
    }
    return true;
  }
}

export const nameOf = (method: DescMethod) => declared(method).name;
