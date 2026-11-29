// SentFollow says when the conversation goes to its end for a message
// this reader sent: once one is sent, the next new latest message from a
// user is taken as it. Messages that load, page in or come from elsewhere
// leave the reader where they are.
export class SentFollow {
  #armed = false;
  #last: string | undefined;

  constructor(last: string | undefined) {
    this.#last = last;
  }

  sent() {
    this.#armed = true;
  }

  // arrived takes the latest user message's id and says whether to go to
  // the end for it.
  arrived(last: string | undefined): boolean {
    const changed = last !== undefined && last !== this.#last;
    this.#last = last;
    if (!changed || !this.#armed) return false;
    this.#armed = false;
    return true;
  }
}
