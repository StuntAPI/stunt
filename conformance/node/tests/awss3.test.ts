import { describe, expect, test } from "bun:test";
import {
  CopyObjectCommand,
  CreateBucketCommand,
  DeleteObjectsCommand,
  GetObjectCommand,
  HeadBucketCommand,
  HeadObjectCommand,
  PutObjectCommand,
  S3Client,
} from "@aws-sdk/client-s3";
import { getSignedUrl } from "@aws-sdk/s3-request-presigner";
import { bootAdapter } from "../helpers";

describe("AWS JavaScript SDK against aws-s3-style", () => {
  test("probes a bucket, uploads with a presigned URL, then copies and batch deletes", async () => {
    const h = await bootAdapter("aws-s3-style");
    const client = new S3Client({
      endpoint: h.base,
      region: "us-east-1",
      forcePathStyle: true,
      credentials: {
        accessKeyId: "AKIAIOSFODNN7EXAMPLE",
        secretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
      },
      maxAttempts: 1,
    });
    try {
      const Bucket = "sdk-storage-contract";
      await client.send(new CreateBucketCommand({ Bucket }));

      // ===== HeadBucket returns the bucket region =====
      expect((await client.send(new HeadBucketCommand({ Bucket }))).BucketRegion).toBe("us-east-1");

      // ===== presigned PutObject accepts SDK-generated checksum parameters =====
      const source = "object +é?versionId=literal";
      const Body = "SDK storage contract";
      const upload = await getSignedUrl(client, new PutObjectCommand({
        Bucket, Key: source, Body,
      }), { expiresIn: 60 });
      expect(new URL(upload).searchParams.get("x-amz-checksum-crc32")).toBeTruthy();
      expect((await fetch(upload, { method: "PUT", body: Body })).status).toBe(200);

      // ===== CopyObject preserves a percent-encoded source key =====
      const Key = "copied";
      const copied = await client.send(new CopyObjectCommand({
        Bucket, Key, CopySource: `${Bucket}/${encodeURIComponent(source)}`,
      }));
      expect(copied.CopyObjectResult?.ETag).toBeTruthy();
      const fetched = await client.send(new GetObjectCommand({ Bucket, Key }));
      expect(await fetched.Body?.transformToString()).toBe(Body);

      // ===== DeleteObjects verifies the SDK checksum and removes both objects =====
      const deleted = await client.send(new DeleteObjectsCommand({
        Bucket, Delete: { Objects: [{ Key }, { Key: source }] },
      }));
      expect(deleted.Deleted?.map((row) => row.Key)).toEqual([Key, source]);
      for (const deletedKey of [Key, source]) {
        await expect(client.send(new HeadObjectCommand({ Bucket, Key: deletedKey }))).rejects.toMatchObject({
          $metadata: { httpStatusCode: 404 },
        });
      }
    } finally {
      client.destroy();
      await h.stop();
    }
  }, { timeout: 30_000 });
});
