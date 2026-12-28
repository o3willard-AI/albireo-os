//! The spec's own samples must survive parse → serialize byte-identically.
use twin::{parse, serialize};

const SPEC_SNAPSHOT: &str = include_str!("spec_snapshot.txt");
const SPEC_DELTA: &str = include_str!("spec_delta.txt");

#[test]
fn spec_samples_serialize_byte_identically() {
    for text in [SPEC_SNAPSHOT, SPEC_DELTA] {
        let m = parse(text).unwrap();
        assert_eq!(
            serialize(&m),
            text,
            "canonical output must match the spec sample"
        );
    }
}
