// How long a finger stays still on the composer before the microphone
// opens: past a tap's, well before a long press's (400 ms).
export const warmAfterMs = 200;

// What a press on keeps for itself, and so never a take.
const controls =
  "button, a, input, textarea, select, label, [role=button], [role=link], [role=option], [data-slot=composer-chip]";

// warmOnHold calls warm when a touch stays still on composer, off its
// controls and not in its editor while that has the focus (where the
// press selects text), for warmAfterMs. It returns the function that
// stops watching.
export function warmOnHold(composer: HTMLElement, warm: () => void): () => void {
  let press: { id: number; x: number; y: number; timer: ReturnType<typeof setTimeout> } | undefined;
  const end = () => {
    if (press) clearTimeout(press.timer);
    press = undefined;
  };
  const down = (event: PointerEvent) => {
    end();
    const target = event.target;
    if (event.pointerType !== "touch" || !event.isPrimary || !(target instanceof Element)) return;
    if (target.closest(controls)) return;
    const editor = target.closest("[contenteditable=true]");
    if (editor?.contains(document.activeElement)) return;
    press = {
      id: event.pointerId,
      x: event.clientX,
      y: event.clientY,
      timer: setTimeout(() => {
        press = undefined;
        warm();
      }, warmAfterMs),
    };
  };
  const move = (event: PointerEvent) => {
    if (
      press?.id === event.pointerId &&
      Math.hypot(event.clientX - press.x, event.clientY - press.y) > 10
    )
      end();
  };
  const up = (event: PointerEvent) => {
    if (press?.id === event.pointerId) end();
  };
  composer.addEventListener("pointerdown", down);
  window.addEventListener("pointermove", move);
  window.addEventListener("pointerup", up);
  window.addEventListener("pointercancel", up);
  return () => {
    end();
    composer.removeEventListener("pointerdown", down);
    window.removeEventListener("pointermove", move);
    window.removeEventListener("pointerup", up);
    window.removeEventListener("pointercancel", up);
  };
}
