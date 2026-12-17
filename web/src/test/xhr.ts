// A fake XMLHttpRequest for uploads: records each request and lets a test
// report upload progress, answer, fail or abort it.
export class FakeXHR {
  static all: FakeXHR[] = [];
  static get last() {
    return FakeXHR.all.at(-1)!;
  }
  method = "";
  url = "";
  responseType = "";
  status = 0;
  response: unknown = null;
  body: FormData | null = null;
  aborted = false;
  upload: { onprogress: ((e: Partial<ProgressEvent>) => void) | null } = { onprogress: null };
  onload: (() => void) | null = null;
  onerror: (() => void) | null = null;
  onabort: (() => void) | null = null;
  constructor() {
    FakeXHR.all.push(this);
  }
  open(method: string, url: string) {
    this.method = method;
    this.url = url;
  }
  send(body: FormData) {
    this.body = body;
  }
  abort() {
    this.aborted = true;
    this.onabort?.();
  }
  // Test controls.
  progress(loaded: number, total: number, lengthComputable = true) {
    this.upload.onprogress?.({ loaded, total, lengthComputable });
  }
  respond(status: number, body: unknown) {
    this.status = status;
    this.response = body;
    this.onload?.();
  }
}
