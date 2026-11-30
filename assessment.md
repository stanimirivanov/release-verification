# Consumer impact for PR #28

1 newly broken · 1 passed · 1 unverified

Newly broken: <code>m1/storefront-original</code>

Target <code>pilot</code> · Counts cover disclosed consumer revisions.

Assessment <code>19fed1d8e9511df2259f8426ea4d05facafb8bb2314d613e4fb510b614040f66</code> · Population <code>fc2510dbd338f223abac542544554b82b761ec90e8dc0ae02315a537928f44bd</code>

Provider <code>stanimirivanov/release-verification</code> · Target <code>pilot</code>

| Live build | Source revision | Artifact SHA-256 |
| --- | --- | --- |
| Baseline | <code>40b5a102433cee8fb0b4f43bb983f1f773e5d8b7</code> | <code>4b8b6a5d3072fac6f0b8521956a718d2e37de2f2b5e0cdd2d04204a4666803ea</code> |
| Candidate | <code>5b28874a8f3e2a37a06570d8b8fe782d72ec2d81</code> | <code>d96d0e2f4a5ead9aa31741ac1d21f305ecda576bb71016cd6b7624727bbd5b34</code> |

### passed · <code>m1/catalog-export</code>

- Owner: <code>demo</code>
- Expected: <code>retrieves B</code>
- Consumer revision: <code>7f37612e15a3cbc0454427b5110309ab3f1243d0b0bf791341d68ccbf2d15dcf</code>
- Assertion revision: <code>331f5a6dff4587031ce0af5d4fb47d09027190aafb57d1c733488a234343b7d9</code>
- Registration revision: <code>5e9cf9dc6f5d230b132d4e0ad2cf0cf917414504fcf065a9f932bd030911793a</code>
- Observed <code>baseline: itemIDs=&#91;&#34;B&#34;&#93;</code>
- Observed <code>candidate: itemIDs=&#91;&#34;B&#34;&#93;</code>

### unverified · <code>m1/storefront-corrected</code>

- Owner: <code>demo</code>
- Expected: <code>retrieves B</code>
- Consumer revision: <code>c402daa7ec382c4d890795887ca4dce2d7b0d794824cc19c3d38bbb8a0dd1f1b</code>
- Assertion revision: <code>331f5a6dff4587031ce0af5d4fb47d09027190aafb57d1c733488a234343b7d9</code>
- Registration revision: <code>04cd689b60ef71816141074a2f174b2db9c575daab55d48a3626bd586a285043</code>
- Missing evidence: <code>missing completed live attempt</code>

### newly exposed failure · <code>m1/storefront-original</code>

- Owner: <code>demo</code>
- Expected: <code>retrieves B</code>
- Consumer revision: <code>69a38827ed7f7f336e57ae699f396d95b33632631b72bce6a048785fc1a68154</code>
- Assertion revision: <code>331f5a6dff4587031ce0af5d4fb47d09027190aafb57d1c733488a234343b7d9</code>
- Registration revision: <code>6d89d7958e9e5c84e29a151fc2d44d636844f82c8c19728f4d2c6fcc88037e49</code>
- Observed <code>baseline: itemIDs=&#91;&#34;B&#34;&#93;</code>
- Observed <code>candidate: itemIDs=&#91;&#93;</code>

Raw attempts and captures are restricted.
