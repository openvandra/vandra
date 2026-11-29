import { useEffect, useState } from "react";

// The invite seed lives only in this mounted page after reading the fragment.
export function useShareEntry() {
  const [value, setValue] = useState(() =>
    location.hash.startsWith("#/share/") ? location.hash.slice(8) : undefined,
  );
  useEffect(() => {
    const read = () => {
      if (location.hash.startsWith("#/share/")) {
        setValue(location.hash.slice(8));
        history.replaceState(null, "", location.pathname + location.search);
      } else if (location.hash) setValue(undefined);
    };
    read();
    addEventListener("hashchange", read);
    return () => removeEventListener("hashchange", read);
  }, []);
  return value;
}
