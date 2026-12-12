# Disclaimer

**CAPTCHABYPASS is published for education, security research, and authorized
testing only.**

The code exists to document how challenge exchanges are put together on the
wire: what a client actually sends, what a server actually checks, and where
the two can disagree. That is useful to people who defend these systems, to
people auditing their own deployments, and to people learning protocol
analysis.

## Terms of use

By running this software you agree that:

1. **You are authorized.** You only point it at systems you own, or at systems
   where you hold written permission from the operator to test. Running it
   against a third party without permission is your decision and your
   responsibility, not the authors'.
2. **You accept the provider terms.** Sites and challenge providers publish
   their own acceptable-use rules. Using this software does not exempt you from
   them.
3. **You follow your local law.** Rules on computer access, automated traffic,
   and data protection differ by jurisdiction. Knowing which ones apply to you
   is your job.
4. **You keep credentials safe.** Tokens, API keys, proxy lists, and `.env`
   files belong on your machine, never in a git remote.

## No warranty

The software is provided "as is", without warranty of any kind, express or
implied, including but not limited to the warranties of merchantability,
fitness for a particular purpose, and non-infringement. See `LICENSE`.

## No liability

In no event shall the authors or copyright holders be liable for any claim,
damages, or other liability, whether in an action of contract, tort, or
otherwise, arising from, out of, or in connection with the software or the use
or other dealings in the software.

## On honesty in the output

One design rule in this project is worth stating plainly: the service never
reports a credential it did not receive. When a provider demands a proof that
cannot be produced without a rendering browser, the response says
`challenge_required` and hands back the challenge object. A benchmark you can
trust is worth more than a green check you cannot.
