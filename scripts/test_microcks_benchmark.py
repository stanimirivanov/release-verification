import pathlib
import subprocess
import tempfile
import unittest


SCRIPT = pathlib.Path(__file__).with_name('check-microcks-benchmark.sh').resolve()


class EnrollmentTest(unittest.TestCase):
    def test_wrong_provider_archive_cannot_start_enrollment(self):
        with tempfile.TemporaryDirectory() as work:
            archive = pathlib.Path(work, 'other.zip')
            archive.write_bytes(b'a different provider build')
            out = pathlib.Path(work, 'evidence')
            result = subprocess.run(['bash', str(SCRIPT), archive, archive, out],
                                    text=True, capture_output=True, check=False)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('baseline archive SHA-256 mismatch', result.stderr)
            self.assertFalse(out.exists())
