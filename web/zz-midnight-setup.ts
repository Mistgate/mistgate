const Real = Date;
const shift = Real.parse(process.env.FAKE_AT!) - Real.now();
const now = () => Real.now() + shift;
class Shifted extends Real {
  constructor(...a: []) {
    super(...((a.length ? a : [now()]) as []));
  }
  static now = now; // a test may put a spy here
}
globalThis.Date = Shifted as DateConstructor;
