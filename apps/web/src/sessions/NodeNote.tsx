import type { TurnNote } from "@vandra/app";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { noteText } from "./turnNote.ts";

// NodeNote is what the Node says happened in a session after a turn, which
// is no failure of the turn's.
export function NodeNote({ note }: { note: TurnNote }) {
  return (
    <Alert>
      <AlertDescription className="whitespace-pre-wrap">{noteText(note)}</AlertDescription>
    </Alert>
  );
}
