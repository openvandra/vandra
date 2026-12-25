import type { Standing } from "@openvandra/keywire/nodekit";
export type LostStanding = Exclude<Standing, "ok">;
