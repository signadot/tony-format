// TonyError is a refusal: an input this implementation will not read, or an
// operation it will not apply. Anything else thrown is a defect.
export class TonyError extends Error {
  constructor(msg: string, line?: number, col?: number) {
    super(line === undefined ? msg : `${msg} at ${line + 1}:${(col ?? 0) + 1}`);
    this.name = "TonyError";
  }
}
