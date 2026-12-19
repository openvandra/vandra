import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { t } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { shareValue } from "./shareAddress.ts";

// Opens a share link made on another Vandra here, where this device is paired.
export function PasteShare() {
  const [text, setText] = useState("");
  const [invalid, setInvalid] = useState(false);
  return (
    <form
      className="grid gap-2"
      onSubmit={(event) => {
        event.preventDefault();
        const value = shareValue(text);
        setInvalid(!value);
        if (value) {
          setText("");
          location.hash = `#/share/${value}`;
        }
      }}
    >
      <div className="flex gap-2">
        <Input
          aria-label={t("guest.paste")}
          placeholder={t("guest.paste")}
          value={text}
          onChange={(event) => {
            setText(event.target.value);
            setInvalid(false);
          }}
        />
        <Button type="submit" variant="outline" disabled={!text.trim()}>
          {t("guest.open")}
        </Button>
      </div>
      {invalid && <FieldError>{t("guest.pasteInvalid")}</FieldError>}
    </form>
  );
}
