import type { Standing } from "@bowl42/keywire/nodekit";
export type LostStanding = Exclude<Standing, "ok">;
