# shaper-webhook

This directory contains the source code for the `shaper-webhook` binary.

## Purpose

The `shaper-webhook` is a Kubernetes admission webhook server that validates and mutates Profile and Assignment CRDs. It:

- Validates that each Profile content specifies exactly one source (inline, objectRef, or webhook).
- Validates Assignment UUID formats, buildarch values, and default assignment rules.
- Mutates Assignments so that their UUID, buildarch and default labels equal the spec. Labels of the user stay unchanged.
- Mutates Profiles so that exactly the exposed content has a UUID label.

## See Also

- [Main README](../../README.md)
- [Design](../../DESIGN.md)
