import { describe, expect, test } from "vitest";
import { contentHash, encodeCanonical, InvalidValueError, sha256Hex } from ".";

const hex = (bytes: Uint8Array): string =>
  Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
const utf8 = (text: string): Uint8Array => new TextEncoder().encode(text);

// The values below are the golden values of the backend (backend/internal/kernel/hash_test.go): the two sides must
// agree on every byte, because a hash that is stored or shared is compared by the other side.
describe("canonical hash shared with the backend [REQ-1615]", () => {
  test("SHA-256 is the standard one, over the bytes of UTF-8", () => {
    expect(sha256Hex(utf8(""))).toBe(
      "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
    );
    expect(sha256Hex(utf8("abc"))).toBe(
      "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
    );
    expect(sha256Hex(utf8("a".repeat(1000)))).toBe(
      "41edece42d63e8d9bf515a9ba6932e1c20cbc9f5a5d134645adb5db1b9737ea3",
    );
    expect(sha256Hex(utf8("프락시움"))).toBe(
      "f4c67c06d58278249bf14008df802f17b948c8881cbc0166cd914a27f7ad412b",
    );
  });

  test("the encoding is the one of the backend", () => {
    expect(hex(encodeCanonical(null))).toBe("00");
    expect(hex(encodeCanonical(-1))).toBe("03ffffffffffffffff");
    expect(hex(encodeCanonical(2n ** 63n - 1n))).toBe("037fffffffffffff" + "ff");
    expect(hex(encodeCanonical(-(2n ** 63n)))).toBe("038000000000000000");
    expect(hex(encodeCanonical("프락시움"))).toBe("04000000000000000ced9484eb9dbdec8b9cec9b80");
    expect(hex(encodeCanonical([1, "a", null, true]))).toBe(
      "050000000000000004030000000000000001040000000000000001610002",
    );
    expect(hex(encodeCanonical(new Uint8Array([1, 2])))).toBe(hex(encodeCanonical([1, 2])));
  });

  test("hashes agree with the backend's golden hashes", () => {
    const nested = { name: "rack-01", tags: ["x", "y"], size: { u: 42, ok: true }, note: null };
    expect(contentHash(null)).toBe(
      "6e340b9cffb37a989ca544e6bb780a2c78901d3fb33738768511a30617afa01d",
    );
    expect(contentHash(true)).toBe(
      "dbc1b4c900ffe48d575b5da5c638040125f65db0fe3e24494b76ea986457d986",
    );
    expect(contentHash(-1)).toBe(
      "339eed010a5e07b4314cb00f1234d636dc30df8fce73917165c299c6b4811804",
    );
    expect(contentHash("hello")).toBe(
      "1d88eab6361a5e887c2ec2fdb69c1babd2bfe872d7fb5d5d1d1242d85d070632",
    );
    expect(contentHash("프락시움")).toBe(
      "fd104680e079611a951546c94074cc5184363cdf6fb22f5ce1c6d5b79d3702b0",
    );
    expect(contentHash({})).toBe(
      "69c29c051218dbea38795b1cdfd816855c312a9cbc0b1daaa79bb9a0b895361a",
    );
    expect(contentHash({ b: 2, a: 1 })).toBe(
      "47a64a2fab90e7ed099a9c51a5f1fb3840f01b9dd276b6b18bd643cb911b48f8",
    );
    expect(contentHash(nested)).toBe(
      "98ab72fd79e156a37fa120b49edae185b165369cf5eed85ee5815c784307576f",
    );
  });

  test("map keys go by the bytes of UTF-8, not by the order of UTF-16 code units", () => {
    expect(contentHash({ 가: 3, z: 2, é: 1 })).toBe(
      "9c04cda2a5e98ee8ad405a7c5f9a4181c85c6b8c42476557457f8f15c465c095",
    );
    // by UTF-16 code units the astral character (D800 DC00) sorts before U+FFFF; by the bytes of UTF-8 it sorts after it
    const astral = String.fromCodePoint(0x10000);
    const encoded = hex(encodeCanonical({ [astral]: 1, "\uffff": 2 }));
    expect(encoded.indexOf(hex(utf8("\uffff")))).toBeLessThan(encoded.indexOf(hex(utf8(astral))));
  });

  test("a value without a canonical form is refused", () => {
    for (const bad of [
      1.5,
      Number.NaN,
      2 ** 53,
      undefined,
      () => 1,
      Symbol("x"),
      new Date(0),
      "\ud800",
      2n ** 63n,
      { a: undefined },
    ]) {
      expect(() => contentHash(bad)).toThrow(InvalidValueError);
    }
  });
});
